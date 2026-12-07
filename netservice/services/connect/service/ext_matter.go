//go:build !nomatter

package service

import (
	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/mdns"
)

// 扩展能力 matter：发现网关所在局域网里的 Matter 设备（PROTOCOL.md §6.5）。
// 网关只转述 DNS-SD 记录；配网、会话与设备控制都在访问端，报文经 datagram 能力收发。
// 用 -tags nomatter 裁掉。
func init() {
	capability.Register(capability.Provider{ID: capability.Matter})
	RegisterExtension("matter", capability.Matter, mdns.DiscoverMatter)
}
