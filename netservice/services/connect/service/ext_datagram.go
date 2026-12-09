//go:build !nodatagram

package service

import (
	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/datagram"
)

// 扩展能力 datagram：在网关上开 UDP 套接字，访问端经一条流按报文收发（PROTOCOL.md §6.4）。
// 用 -tags nodatagram 裁掉。
func init() {
	capability.Register(capability.Provider{
		ID: capability.Datagram,
		Params: func() map[string]interface{} {
			return map[string]interface{}{"broadcast": datagram.BroadcastSupported, "multicast": true, "bind": true}
		},
	})
	RegisterExtension("datagram", capability.Datagram, datagram.Serve)
}
