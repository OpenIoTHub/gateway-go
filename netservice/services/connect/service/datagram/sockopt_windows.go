//go:build windows

package datagram

import "syscall"

// BroadcastSupported 报告本平台能否给套接字打开 SO_BROADCAST（能力参数 broadcast）。
const BroadcastSupported = true

func setBroadcast(fd uintptr) error {
	return syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
}
