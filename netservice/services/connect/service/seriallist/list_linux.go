package seriallist

import (
	"os"
	"path/filepath"
	"strings"
)

// Supported 报告本平台能列出串口（serial 能力的参数 list）。
const Supported = true

// sysfs 与设备目录的位置（测试会替换）。
var (
	sysClassTTY = "/sys/class/tty"
	devDir      = "/dev"
)

// usbAncestorDepth：从 tty 的设备目录往上找 USB 设备目录最多走几层
// （usb-serial 是 ttyUSB0 → 接口 → 设备，cdc_acm 是接口 → 设备）。
const usbAncestorDepth = 4

// listPorts 读 sysfs：/sys/class/tty 下有 device 链接的才是真实的串口，
// USB 串口往上找到带 idVendor 的 USB 设备目录读描述符字符串。只读 sysfs，不打开串口。
func listPorts() ([]Port, error) {
	entries, err := os.ReadDir(sysClassTTY)
	if err != nil {
		return nil, err
	}
	var ports []Port
	for _, e := range entries {
		name := e.Name()
		ttyDir := filepath.Join(sysClassTTY, name)
		device, err := filepath.EvalSymlinks(filepath.Join(ttyDir, "device"))
		if err != nil {
			// 虚拟终端、伪终端没有 device
			continue
		}
		// 8250 驱动总是登记 ttyS0…ttySn，没有硬件的那些类型是 0（PORT_UNKNOWN）
		if t, err := readAttr(filepath.Join(ttyDir, "type")); err == nil && t == "0" {
			continue
		}
		devPath := filepath.Join(devDir, name)
		if _, err := os.Stat(devPath); err != nil {
			// 容器里能看到主机的 sysfs，却没有对应的设备文件：打不开的不列
			continue
		}
		port := Port{Name: devPath}
		if usb := usbDevice(device); usb != "" {
			port.VID, _ = readAttr(filepath.Join(usb, "idVendor"))
			port.PID, _ = readAttr(filepath.Join(usb, "idProduct"))
			port.Description, _ = readAttr(filepath.Join(usb, "product"))
			port.Manufacturer, _ = readAttr(filepath.Join(usb, "manufacturer"))
			port.SerialNumber, _ = readAttr(filepath.Join(usb, "serial"))
		}
		ports = append(ports, port)
	}
	return ports, nil
}

// usbDevice 从 tty 的设备目录往上找 USB 设备目录（有 idVendor 的那一层）；不是 USB 设备时返回 ""。
func usbDevice(device string) string {
	dir := device
	for i := 0; i <= usbAncestorDepth; i++ {
		if _, err := os.Stat(filepath.Join(dir, "idVendor")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir || !strings.Contains(parent, "/devices/") {
			break
		}
		dir = parent
	}
	return ""
}

// readAttr 读一个 sysfs 属性的第一行，去掉首尾空白。
func readAttr(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := string(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s), nil
}
