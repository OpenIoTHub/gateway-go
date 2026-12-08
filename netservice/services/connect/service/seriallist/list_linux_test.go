package seriallist

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeSysfs 在临时目录里搭一个 sysfs：一个 CP2102N（usb-serial，ttyUSB0），
// 一个 CDC ACM 设备（ttyACM0），一个有硬件的 8250 串口（ttyS0），一个没有硬件的（ttyS1），
// 一个虚拟终端（tty1），一个容器里看得到却没有设备文件的（ttyUSB9）。
func fakeSysfs(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	dev := filepath.Join(root, "dev")
	mkdir := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, content string) {
		mkdir(filepath.Dir(p))
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, name string) {
		mkdir(filepath.Dir(name))
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	class := filepath.Join(sys, "class", "tty")

	cp2102 := filepath.Join(sys, "devices", "pci0000:00", "0000:00:14.0", "usb1", "1-1")
	write(filepath.Join(cp2102, "idVendor"), "10c4\n")
	write(filepath.Join(cp2102, "idProduct"), "ea60\n")
	write(filepath.Join(cp2102, "product"), "CP2102N USB to UART Bridge Controller\n")
	write(filepath.Join(cp2102, "manufacturer"), "Silicon Labs\n")
	write(filepath.Join(cp2102, "serial"), "9a7c0f2e\n")
	usbSerial := filepath.Join(cp2102, "1-1:1.0", "ttyUSB0")
	mkdir(usbSerial)
	link(usbSerial, filepath.Join(class, "ttyUSB0", "device"))

	acm := filepath.Join(sys, "devices", "pci0000:00", "0000:00:14.0", "usb1", "1-2")
	write(filepath.Join(acm, "idVendor"), "1915\n")
	write(filepath.Join(acm, "idProduct"), "520f\n")
	// 没有 serial、manufacturer 文件的设备
	write(filepath.Join(acm, "product"), "nRF52 USB Dongle\n")
	acmIface := filepath.Join(acm, "1-2:1.0")
	mkdir(acmIface)
	link(acmIface, filepath.Join(class, "ttyACM0", "device"))

	uart := filepath.Join(sys, "devices", "platform", "serial8250")
	mkdir(uart)
	link(uart, filepath.Join(class, "ttyS0", "device"))
	write(filepath.Join(class, "ttyS0", "type"), "4\n")
	link(uart, filepath.Join(class, "ttyS1", "device"))
	write(filepath.Join(class, "ttyS1", "type"), "0\n")

	mkdir(filepath.Join(class, "tty1"))

	other := filepath.Join(sys, "devices", "pci0000:00", "0000:00:14.0", "usb1", "1-3", "1-3:1.0", "ttyUSB9")
	mkdir(other)
	link(other, filepath.Join(class, "ttyUSB9", "device"))

	for _, name := range []string{"ttyUSB0", "ttyACM0", "ttyS0", "ttyS1", "tty1"} {
		write(filepath.Join(dev, name), "")
	}

	origClass, origDev := sysClassTTY, devDir
	sysClassTTY, devDir = class, dev
	t.Cleanup(func() { sysClassTTY, devDir = origClass, origDev })
}

func TestListPortsFromSysfs(t *testing.T) {
	fakeSysfs(t)
	ports, err := List()
	if err != nil {
		t.Fatal(err)
	}
	want := []Port{
		{Name: devDir + "/ttyACM0", Description: "nRF52 USB Dongle", VID: "1915", PID: "520F"},
		{Name: devDir + "/ttyS0"},
		{Name: devDir + "/ttyUSB0", Description: "CP2102N USB to UART Bridge Controller", Manufacturer: "Silicon Labs",
			SerialNumber: "9a7c0f2e", VID: "10C4", PID: "EA60"},
	}
	if len(ports) != len(want) {
		t.Fatalf("ports = %+v", ports)
	}
	for i := range want {
		if ports[i] != want[i] {
			t.Errorf("第 %d 个 = %+v, 期望 %+v", i, ports[i], want[i])
		}
	}
}

func TestListPortsWithoutSysfs(t *testing.T) {
	origClass := sysClassTTY
	sysClassTTY = filepath.Join(t.TempDir(), "missing")
	defer func() { sysClassTTY = origClass }()
	if _, err := List(); err == nil {
		t.Fatal("没有 sysfs 时应当报错")
	}
}
