package service

import (
	"log"
	"net"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/mdns"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/tapTun"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// builtin 是内置的子服务：NewService.Type → 所属能力与处理函数。
var builtin = map[string]extension{
	"tap":                {capability.Tap, tapTun.NewTap},
	"tun":                {capability.Tun, tapTun.NewTun},
	"mDNSFind":           {capability.MDNS, mdns.FindAllmDNS},
	"scanPort":           {capability.PortScan, ScanPort},
	"ListenMulticastUDP": {capability.Multicast, ListenMulticastUDP},
	"GetSystemStatus":    {capability.SysStatus, GetSystemStatus},
	"GetIPv6Addr":        {capability.IPv6, GetIPv6Addr},
}

// ServiceHdl 分发一条 NewService 请求。
// 不认识的类型、被裁掉或被配置关掉的能力，应答都是 Unknown service type：
// 访问端分不出也不需要分出"旧网关没有"和"这个网关不提供"。
func ServiceHdl(stream net.Conn, service *models.NewService) error {
	// 网关信息属于核心，不能被关掉：访问端靠它得知别的能力有没有
	if service.Type == "GetGatewayInfo" {
		return GetGatewayInfo(stream, service)
	}
	svc, ok := builtin[service.Type]
	if !ok {
		svc, ok = findExtension(service.Type)
	}
	if ok && !capability.Enabled(svc.capability) {
		log.Printf("能力 %s 未开启，拒绝 %s 请求", svc.capability, service.Type)
		ok = false
	}
	if !ok {
		err := msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "Unknown service type"})
		if err != nil {
			return err
		}
		return stream.Close()
	}
	return svc.handler(stream, service)
}
