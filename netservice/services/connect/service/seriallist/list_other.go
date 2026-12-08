//go:build !linux && !windows && (!darwin || ios)

package seriallist

import "errors"

// Supported 报告本平台能列出串口（serial 能力的参数 list）。
const Supported = false

func listPorts() ([]Port, error) {
	return nil, errors.New("listing serial ports is not supported on this platform")
}
