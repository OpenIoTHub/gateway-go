package seriallist

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

func TestNormalizeID(t *testing.T) {
	for in, want := range map[string]string{
		"10c4":   "10C4",
		"EA60":   "EA60",
		"0x1a86": "1A86",
		"403":    "0403",
		" 55d4 ": "55D4",
		"":       "",
		"12345":  "",
		"zz00":   "",
	} {
		if got := normalizeID(in); got != want {
			t.Errorf("normalizeID(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestParseInstanceID(t *testing.T) {
	for id, want := range map[string]instanceInfo{
		`USB\VID_10C4&PID_EA60\9A7C0F2E`:                 {vid: "10C4", pid: "EA60", serial: "9A7C0F2E"},
		`USB\VID_1a86&PID_55d4\5&2D9C4A1&0&3`:            {vid: "1A86", pid: "55D4"},
		`USB\VID_1915&PID_520F&MI_00\7&1F2E3D4C&0&0000`:  {vid: "1915", pid: "520F", composite: true},
		`USB\VID_1915&PID_520F\E3A4B5C6D7E8`:             {vid: "1915", pid: "520F", serial: "E3A4B5C6D7E8"},
		`FTDIBUS\VID_0403+PID_6001+A50285BIA\0000`:       {vid: "0403", pid: "6001", serial: "A50285BI"},
		`FTDIBUS\VID_0403+PID_6010+FT2X3Y4ZB\0000`:       {vid: "0403", pid: "6010", serial: "FT2X3Y4Z"},
		`FTDIBUS\VID_0403+PID_6015\0000`:                 {vid: "0403", pid: "6015"},
		`ACPI\PNP0501\1`:                                 {},
		`BTHENUM\{00001101-0000-1000-8000-00805f9b34fb}`: {},
		``: {},
	} {
		if got := parseInstanceID(id); got != want {
			t.Errorf("parseInstanceID(%q) = %+v, 期望 %+v", id, got, want)
		}
	}
}

// ioregSample 是 `ioreg -a -l -r -c IOUSBHostDevice` 的输出删减后的样子：
// 一个 CP2102N（串口在接口下面的驱动下面，接口节点带 idVendor 却没有字符串），一个没有串口的 USB 设备。
const ioregSample = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<array>
	<dict>
		<key>IORegistryEntryName</key>
		<string>CP2102N USB to UART Bridge Controller</string>
		<key>idVendor</key>
		<integer>4292</integer>
		<key>idProduct</key>
		<integer>60000</integer>
		<key>USB Product Name</key>
		<string>CP2102N USB to UART Bridge Controller</string>
		<key>USB Vendor Name</key>
		<string>Silicon Labs</string>
		<key>USB Serial Number</key>
		<string>9a7c0f2e</string>
		<key>sessionID</key>
		<integer>18446744073709551615</integer>
		<key>kUSBAddress</key>
		<data>AAE=</data>
		<key>Built-In</key>
		<false/>
		<key>IORegistryEntryChildren</key>
		<array>
			<dict>
				<key>IORegistryEntryName</key>
				<string>IOUSBHostInterface@0</string>
				<key>idVendor</key>
				<integer>4292</integer>
				<key>idProduct</key>
				<integer>60000</integer>
				<key>IORegistryEntryChildren</key>
				<array>
					<dict>
						<key>IORegistryEntryChildren</key>
						<array>
							<dict>
								<key>IOCalloutDevice</key>
								<string>/dev/cu.usbserial-9a7c0f2e</string>
								<key>IODialinDevice</key>
								<string>/dev/tty.usbserial-9a7c0f2e</string>
								<key>IOTTYBaseName</key>
								<string>usbserial-</string>
							</dict>
						</array>
					</dict>
				</array>
			</dict>
		</array>
	</dict>
	<dict>
		<key>idVendor</key>
		<integer>1452</integer>
		<key>idProduct</key>
		<integer>834</integer>
		<key>kUSBProductString</key>
		<string>Keyboard</string>
		<key>Removable</key>
		<true/>
	</dict>
</array>
</plist>
`

func TestUSBPortsFromIORegistry(t *testing.T) {
	root, err := parsePlist(strings.NewReader(ioregSample))
	if err != nil {
		t.Fatal(err)
	}
	ports := usbPortsFromIORegistry(root)
	want := Port{
		Name:         "/dev/cu.usbserial-9a7c0f2e",
		Description:  "CP2102N USB to UART Bridge Controller",
		Manufacturer: "Silicon Labs",
		SerialNumber: "9a7c0f2e",
		VID:          "10C4",
		PID:          "EA60",
	}
	if len(ports) != 1 || ports[want.Name] != want {
		t.Fatalf("ports = %+v", ports)
	}
}

func TestParsePlistErrors(t *testing.T) {
	for _, bad := range []string{"", "<plist>", "<plist><dict><key>a</key><integer>x</integer></dict></plist>"} {
		if _, err := parsePlist(strings.NewReader(bad)); err == nil {
			t.Errorf("parsePlist(%q) 应当出错", bad)
		}
	}
}

func TestServe(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(remote, &models.NewService{Type: "serialList"}) }()
	_ = local.SetDeadline(time.Now().Add(20 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := m.(*models.JsonResponse)
	if !ok {
		t.Fatalf("期望 JsonResponse，得到 %T", m)
	}
	if !Supported {
		// 枚举失败：Code 1，Msg 写原因（§6.7）
		if r.Code != 1 || r.Msg == "" || r.Msg == "Success" {
			t.Fatalf("不支持的平台应当回失败: %+v", r)
		}
		return
	}
	if r.Code != 0 || r.Msg != "Success" {
		t.Fatalf("应答 = %+v", r)
	}
	// 每一项都有全部六个字段，一个串口都没有时 ports 是空数组而不是 null
	var reply struct {
		Ports []map[string]*string `json:"ports"`
	}
	if err := json.Unmarshal([]byte(r.Result), &reply); err != nil || reply.Ports == nil {
		t.Fatalf("Result = %s, %v", r.Result, err)
	}
	for _, p := range reply.Ports {
		for _, k := range []string{"name", "description", "manufacturer", "serialNumber", "vid", "pid"} {
			if p[k] == nil {
				t.Fatalf("%v 缺少 %s", p, k)
			}
		}
		if *p["name"] == "" {
			t.Fatalf("串口没有名字: %v", p)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// 应答之后关流
	if _, err := local.Read(make([]byte, 1)); err == nil {
		t.Fatal("应答之后流没有关")
	}
}
