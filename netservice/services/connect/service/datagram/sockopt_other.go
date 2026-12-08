//go:build !unix && !windows

package datagram

import "errors"

// BroadcastSupported 报告本平台能否给套接字打开 SO_BROADCAST（能力参数 broadcast）。
const BroadcastSupported = false

func setBroadcast(uintptr) error {
	return errors.ErrUnsupported
}
