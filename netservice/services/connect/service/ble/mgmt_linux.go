//go:build linux && !android

package ble

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// mgmtProbeTimeout：内核对 mgmt 命令的应答是立即的。
const mgmtProbeTimeout = 2 * time.Second

// mgmtSocket 是内核蓝牙管理接口的一个套接字（HCI_CHANNEL_CONTROL）。bluetoothd 用同一个接口驱动扫描，
// 内核把每个 Device Found 事件发给所有受信任的套接字，所以这里能和 bluetoothd 并存，
// 拿到广播的原始字节、地址类型与能否连接。受信任要求进程有 CAP_NET_ADMIN；
// 套接字只能在初始网络命名空间里打开（Docker 要 --net=host）。
type mgmtSocket struct {
	f *os.File
}

// openMgmt 打开套接字，并用一条只有受信任的套接字才能发的只读命令确认收得到 Device Found。
func openMgmt(index uint16) (*mgmtSocket, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.BTPROTO_HCI)
	if err != nil {
		return nil, fmt.Errorf("cannot open a Bluetooth management socket: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrHCI{Dev: mgmtIndexNone, Channel: unix.HCI_CHANNEL_CONTROL}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("cannot bind the Bluetooth management socket: %w", err)
	}
	m := &mgmtSocket{f: os.NewFile(uintptr(fd), "bluetooth-mgmt")}
	if err := m.probe(index); err != nil {
		m.f.Close()
		return nil, err
	}
	return m, nil
}

func (m *mgmtSocket) probe(index uint16) error {
	if err := m.f.SetReadDeadline(time.Now().Add(mgmtProbeTimeout)); err != nil {
		return err
	}
	defer m.f.SetReadDeadline(time.Time{})
	if _, err := m.f.Write(mgmtCommand(mgmtOpReadAdvFeatures, index, nil)); err != nil {
		return fmt.Errorf("cannot write to the Bluetooth management socket: %w", err)
	}
	buf := make([]byte, 1024)
	for {
		n, err := m.f.Read(buf)
		if err != nil {
			return fmt.Errorf("no answer on the Bluetooth management socket: %w", err)
		}
		event, _, params, ok := parseMgmtPacket(buf[:n])
		if !ok {
			continue
		}
		opcode, status, ok := commandResult(event, params)
		if !ok || opcode != mgmtOpReadAdvFeatures {
			continue
		}
		switch status {
		case mgmtStatusPermissionDenied:
			return errors.New("the process lacks CAP_NET_ADMIN")
		case mgmtStatusUnknownCommand:
			return errors.New("the kernel is too old")
		}
		// 成功，或者控制器不支持这条命令：都说明这个套接字是受信任的
		return nil
	}
}

// run 读事件，把每个 LE 的 Device Found 交给 found，直到套接字出错。
func (m *mgmtSocket) run(found func(index uint16, adv *Advertisement)) {
	defer m.f.Close()
	// 扩展广播的数据最长 1650 字节
	buf := make([]byte, 4096)
	for {
		n, err := m.f.Read(buf)
		if err != nil {
			return
		}
		event, index, params, ok := parseMgmtPacket(buf[:n])
		if !ok || event != mgmtEvDeviceFound {
			continue
		}
		if adv, ok := parseDeviceFound(params); ok {
			found(index, adv)
		}
	}
}
