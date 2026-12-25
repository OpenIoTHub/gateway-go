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
	"DirectP2P":          {capability.P2P, DirectP2P},
}

// ServiceHdl 分发一条 NewService 请求。
// 不认识的类型、被裁掉或被配置关掉的能力，应答都是 Unknown service type：
// 访问端分不出也不需要分出"旧网关没有"和"这个网关不提供"。
func ServiceHdl(stream net.Conn, service *models.NewService) error {
	return ServiceHdlWithToken(stream, service, "")
}

// ServiceHdlWithToken 分发一条 NewService 请求，并传入当前会话绑定的服务器 token。
func ServiceHdlWithToken(stream net.Conn, service *models.NewService, tokenStr string) error {
	// 网关信息属于核心，不能被关掉：访问端靠它得知别的能力有没有
	if service.Type == "GetGatewayInfo" {
		return GetGatewayInfo(stream, service)
	}
	svc, ok := lookup(service.Type)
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
	if service.Type == "DirectP2P" {
		return DirectP2PWithToken(stream, service, tokenStr)
	}
	if service.Type == "GetIPv6Addr" {
		return GetIPv6AddrWithToken(stream, service, tokenStr)
	}
	return svc.handler(stream, service)
}

func lookup(serviceType string) (extension, bool) {
	svc, ok := builtin[serviceType]
	if !ok {
		svc, ok = findExtension(serviceType)
	}
	return svc, ok
}

// Status 说明本网关会不会受理某种 NewService 请求：
// known 为 false 表示不认识这个类型；known 而 enabled 为 false 表示它所属的能力被裁剪或关闭了。
func Status(serviceType string) (known, enabled bool) {
	if serviceType == "GetGatewayInfo" {
		return true, true
	}
	svc, ok := lookup(serviceType)
	if !ok {
		return false, false
	}
	return true, capability.Enabled(svc.capability)
}
