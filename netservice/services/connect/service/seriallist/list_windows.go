package seriallist

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Supported 报告本平台能列出串口（serial 能力的参数 list）。
const Supported = true

// devpkeyBusReportedDeviceDesc 是设备自己报告的产品名（USB 的 iProduct 字符串），
// 不是驱动 INF 里写的通用名字。
var devpkeyBusReportedDeviceDesc = windows.DEVPROPKEY{
	FmtID: windows.DEVPROPGUID{Data1: 0x540b947e, Data2: 0x8b40, Data3: 0x45bc, Data4: [8]byte{0xa8, 0xa2, 0x6a, 0x0b, 0x89, 0x4c, 0xbd, 0xa2}},
	PID:   4,
}

// portClasses：USB 串口多数在"端口"类里，CDC 调制解调器类的设备也有 COM 口。
var portClasses = []string{"Ports", "Modem"}

var (
	cfgmgr32          = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMGetParent   = cfgmgr32.NewProc("CM_Get_Parent")
	procCMGetDeviceID = cfgmgr32.NewProc("CM_Get_Device_IDW")
)

const (
	maxDeviceIDLen = 200 // MAX_DEVICE_ID_LEN
	crSuccess      = 0   // CR_SUCCESS
)

// listPorts 用 SetupAPI 列出"端口"和"调制解调器"两类设备里的 COM 口：
// 端口名在设备的注册表键 PortName 里，USB 的 VID / PID / 序列号从设备实例 ID 里解析。
// description 是设备报告的产品字符串，没有时用驱动给的设备名。
// Windows 不经集线器读描述符就拿不到 USB 的厂商字符串，manufacturer 为 ""。
func listPorts() ([]Port, error) {
	seen := map[string]bool{}
	var ports []Port
	var lastErr error
	for _, class := range portClasses {
		guids, err := windows.SetupDiClassGuidsFromNameEx(class, "")
		if err != nil {
			lastErr = err
			continue
		}
		for i := range guids {
			found, err := listClass(&guids[i], seen)
			if err != nil {
				lastErr = err
				continue
			}
			ports = append(ports, found...)
		}
	}
	if ports == nil && lastErr != nil {
		return nil, lastErr
	}
	return ports, nil
}

func listClass(guid *windows.GUID, seen map[string]bool) ([]Port, error) {
	set, err := windows.SetupDiGetClassDevsEx(guid, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	var ports []Port
	for i := 0; ; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if err == windows.ERROR_NO_MORE_ITEMS {
				break
			}
			continue
		}
		name := portName(set, data)
		if !strings.HasPrefix(strings.ToUpper(name), "COM") || seen[name] {
			continue
		}
		seen[name] = true
		port := Port{Name: name}
		if id, err := set.DeviceInstanceID(data); err == nil {
			info := parseInstanceID(id)
			if info.composite && info.serial == "" {
				// 复合设备的串口是一个接口，序列号在上一层的 USB 设备上
				if parent, ok := parentInstanceID(data.DevInst); ok {
					if p := parseInstanceID(parent); p.vid == info.vid && p.pid == info.pid {
						info.serial = p.serial
					}
				}
			}
			port.VID, port.PID, port.SerialNumber = info.vid, info.pid, info.serial
		}
		if port.VID != "" {
			if desc, err := windows.SetupDiGetDeviceProperty(set, data, &devpkeyBusReportedDeviceDesc); err == nil {
				port.Description, _ = desc.(string)
			}
			if port.Description == "" {
				// 设备没有报告产品字符串：用驱动给的设备名（§6.7 允许）
				if desc, err := set.DeviceRegistryProperty(data, windows.SPDRP_DEVICEDESC); err == nil {
					port.Description, _ = desc.(string)
				}
			}
		}
		ports = append(ports, port)
	}
	return ports, nil
}

// portName 读设备注册表键里的 PortName（COM3 这样的名字）。
func portName(set windows.DevInfo, data *windows.DevInfoData) string {
	h, err := set.OpenDevRegKey(data, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, windows.KEY_READ)
	if err != nil {
		return ""
	}
	key := registry.Key(h)
	defer key.Close()
	name, _, err := key.GetStringValue("PortName")
	if err != nil {
		return ""
	}
	return name
}

// parentInstanceID 返回上一层设备的实例 ID。
func parentInstanceID(inst windows.DEVINST) (string, bool) {
	if procCMGetParent.Find() != nil || procCMGetDeviceID.Find() != nil {
		return "", false
	}
	var parent windows.DEVINST
	if r, _, _ := procCMGetParent.Call(uintptr(unsafe.Pointer(&parent)), uintptr(inst), 0); r != crSuccess {
		return "", false
	}
	buf := make([]uint16, maxDeviceIDLen+1)
	if r, _, _ := procCMGetDeviceID.Call(uintptr(parent), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0); r != crSuccess {
		return "", false
	}
	return windows.UTF16ToString(buf), true
}
