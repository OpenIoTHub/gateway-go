package seriallist

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// 本文件是与平台无关的解析：Windows 的设备实例 ID，macOS 的 ioreg 输出。
// 放在没有构建标签的文件里，在任何平台上都能测试。

// instanceInfo 是从 Windows 设备实例 ID 里解析出的 USB 标识。
type instanceInfo struct {
	vid, pid, serial string
	// composite：复合设备的一个接口（ID 里有 MI_xx），序列号在上一层设备上
	composite bool
}

var vidPIDPattern = regexp.MustCompile(`(?i)VID_([0-9A-F]{4})[&+]PID_([0-9A-F]{4})`)

// parseInstanceID 解析 USB\VID_10C4&PID_EA60\0001、USB\VID_1915&PID_520F&MI_00\7&1F2E&0&0000、
// FTDIBUS\VID_0403+PID_6001+A50285BIA\0000 这样的设备实例 ID。不是 USB 设备时返回零值。
func parseInstanceID(id string) instanceInfo {
	parts := strings.Split(id, `\`)
	if len(parts) < 2 {
		return instanceInfo{}
	}
	m := vidPIDPattern.FindStringSubmatch(parts[1])
	if m == nil {
		return instanceInfo{}
	}
	info := instanceInfo{vid: strings.ToUpper(m[1]), pid: strings.ToUpper(m[2])}
	switch strings.ToUpper(parts[0]) {
	case "USB":
		info.composite = strings.Contains(strings.ToUpper(parts[1]), "&MI_")
		// 设备没有序列号时 Windows 自己生成一个带 & 的实例名，那不是序列号
		if len(parts) >= 3 && parts[2] != "" && !strings.Contains(parts[2], "&") {
			info.serial = parts[2]
		}
	case "FTDIBUS":
		// FTDI 的驱动把序列号接在 PID 后面，再加一个通道字母（A、B…）
		rest := parts[1][strings.Index(parts[1], m[0])+len(m[0]):]
		if serial := strings.TrimPrefix(rest, "+"); len(serial) > 1 && serial != rest {
			if last := serial[len(serial)-1]; last >= 'A' && last <= 'H' {
				serial = serial[:len(serial)-1]
			}
			info.serial = serial
		}
	}
	return info
}

// plistValue 解出 Apple XML plist 里的一个值：dict → map[string]any，array → []any，
// string / date → string，integer → int64，real → float64，true / false → bool，data → []byte。
func plistValue(d *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		dict := map[string]any{}
		key := ""
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "key" {
					if err := d.DecodeElement(&key, &t); err != nil {
						return nil, err
					}
					continue
				}
				v, err := plistValue(d, t)
				if err != nil {
					return nil, err
				}
				dict[key] = v
			case xml.EndElement:
				return dict, nil
			}
		}
	case "array":
		list := []any{}
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				v, err := plistValue(d, t)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			case xml.EndElement:
				return list, nil
			}
		}
	case "true", "false":
		if err := d.Skip(); err != nil {
			return nil, err
		}
		return start.Name.Local == "true", nil
	}
	var text string
	if err := d.DecodeElement(&text, &start); err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	switch start.Name.Local {
	case "integer":
		if n, err := strconv.ParseInt(text, 0, 64); err == nil {
			return n, nil
		}
		// ioreg 把无符号的大数写成十进制，超出 int64 时按无符号解
		n, err := strconv.ParseUint(text, 0, 64)
		return int64(n), err
	case "real":
		return strconv.ParseFloat(text, 64)
	case "data":
		return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	}
	return text, nil
}

// parsePlist 解出整个 plist 文档的根值。
func parsePlist(r io.Reader) (any, error) {
	d := xml.NewDecoder(r)
	for {
		tok, err := d.Token()
		if err != nil {
			if err == io.EOF {
				return nil, errors.New("plist has no value")
			}
			return nil, err
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local != "plist" {
			return plistValue(d, t)
		}
	}
}

// usbPortsFromIORegistry 在 `ioreg -a -l -r -c IOUSBHostDevice` 的输出里找串口：
// 每个 USB 设备节点的子树里带 IOCalloutDevice 的就是它的串口（/dev/cu.…）。
// 返回 串口名 → 带 USB 标识的 Port。
func usbPortsFromIORegistry(root any) map[string]Port {
	ports := map[string]Port{}
	var visit func(node any, usb *Port)
	visit = func(node any, usb *Port) {
		switch n := node.(type) {
		case []any:
			for _, child := range n {
				visit(child, usb)
			}
		case map[string]any:
			if vid, ok := n["idVendor"].(int64); ok {
				pid, _ := n["idProduct"].(int64)
				next := Port{
					VID:          fmt.Sprintf("%04X", uint16(vid)),
					PID:          fmt.Sprintf("%04X", uint16(pid)),
					Description:  firstString(n, "USB Product Name", "kUSBProductString"),
					Manufacturer: firstString(n, "USB Vendor Name", "kUSBVendorString"),
					SerialNumber: firstString(n, "USB Serial Number", "kUSBSerialNumberString"),
				}
				// 接口节点（IOUSBHostInterface）也带 idVendor，但不一定带设备的字符串
				if usb != nil && usb.VID == next.VID && usb.PID == next.PID {
					if next.Description == "" {
						next.Description = usb.Description
					}
					if next.Manufacturer == "" {
						next.Manufacturer = usb.Manufacturer
					}
					if next.SerialNumber == "" {
						next.SerialNumber = usb.SerialNumber
					}
				}
				usb = &next
			}
			if callout, ok := n["IOCalloutDevice"].(string); ok && callout != "" && usb != nil {
				port := *usb
				port.Name = callout
				ports[callout] = port
			}
			if children, ok := n["IORegistryEntryChildren"]; ok {
				visit(children, usb)
			}
		}
	}
	visit(root, nil)
	return ports
}

func firstString(dict map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := dict[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
