//go:build !noble

package service

import (
	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/ble"
)

// 扩展能力 ble：经网关的蓝牙控制器扫描广播、建立 GATT 连接（PROTOCOL.md §6.6）。
// 只在有可用控制器时列出（目前只有 Linux 的 BlueZ）。用 -tags noble 裁掉。
func init() {
	capability.Register(capability.Provider{
		ID:        capability.BLE,
		Available: ble.Available,
		Params: func() map[string]interface{} {
			params := map[string]interface{}{"connections": ble.Connections(), "active": ble.Active()}
			// raw 缺省为 false：只有 data 确实是原始字节时才报
			if ble.Raw() {
				params["raw"] = true
			}
			return params
		},
	})
	RegisterExtension("ble", capability.BLE, ble.Serve)
}
