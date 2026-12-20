//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package service

import "syscall"

func reuseAddrPortControl(_, _ string, _ syscall.RawConn) error {
	return nil
}
