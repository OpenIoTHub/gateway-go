//go:build darwin && !ios

package seriallist

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"time"
)

// Supported 报告本平台能列出串口（serial 能力的参数 list）。
const Supported = true

// ioregTimeout：ioreg 遍历一遍 USB 设备树通常不到一秒。
const ioregTimeout = 5 * time.Second

// usbClasses 是 USB 设备节点的类名：10.11 起是 IOUSBHostDevice，更早是 IOUSBDevice。
var usbClasses = []string{"IOUSBHostDevice", "IOUSBDevice"}

// listPorts 列出 /dev/cu.*（访问端打开串口用 callout 设备，不等载波），
// USB 标识从 ioreg 的设备树里取。发布版不带 cgo，用不了 IOKit，所以调用系统自带的 ioreg；
// 它不可用时只列名字。
func listPorts() ([]Port, error) {
	names, err := filepath.Glob("/dev/cu.*")
	if err != nil {
		return nil, err
	}
	usb := usbPorts()
	ports := make([]Port, 0, len(names))
	for _, name := range names {
		port := usb[name]
		port.Name = name
		ports = append(ports, port)
	}
	return ports, nil
}

func usbPorts() map[string]Port {
	for _, class := range usbClasses {
		ctx, cancel := context.WithTimeout(context.Background(), ioregTimeout)
		out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-l", "-r", "-c", class).Output()
		cancel()
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			continue
		}
		root, err := parsePlist(bytes.NewReader(out))
		if err != nil {
			continue
		}
		if ports := usbPortsFromIORegistry(root); len(ports) > 0 {
			return ports
		}
	}
	return nil
}
