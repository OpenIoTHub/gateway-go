package service

import (
	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/seriallist"
)

// serialList 属于 serial 能力（PROTOCOL.md §6.7）：列出串口与 USB 标识，访问端据此认出协调器，
// 再用 ConnectSerialPort 打开。能列的平台上 serial 带参数 list:true；serial 被关掉时它也一起关掉。
func init() {
	if !seriallist.Supported {
		return
	}
	capability.SetParams(capability.Serial, func() map[string]interface{} {
		return map[string]interface{}{"list": true}
	})
	RegisterExtension("serialList", capability.Serial, seriallist.Serve)
}
