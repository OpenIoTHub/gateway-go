package client

import (
	"fmt"
	"log"
	"net"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/gateway-go/v2/services"
	"github.com/grandcat/zeroconf"
)

var (
	mdnsServerMu sync.Mutex
	mdnsServer   *zeroconf.Server
)

// registerGatewayMDNS 在局域网里广播本网关，App 据此发现网关并通过本地 gRPC 绑定。
func registerGatewayMDNS(gRpcPort int) {
	server, err := zeroconf.Register(
		fmt.Sprintf("OpenIoTHubGateway-%s", config.ConfigMode.GatewayUUID),
		"_openiothub-gateway._tcp",
		"local.",
		gRpcPort,
		gatewayTXT(),
		nil,
	)
	if err != nil {
		log.Printf("mDNS 注册失败: %v", err)
		return
	}
	mdnsServerMu.Lock()
	mdnsServer = server
	mdnsServerMu.Unlock()
	// TXT 里带着登录信息（run_id、server_host）。登录往往发生在广播开始之后
	// （App 通过 gRPC 注入 token、自动登录成功、网关被删除），变化时要刷新
	var mu sync.Mutex
	refresh := func() {
		mu.Lock()
		defer mu.Unlock()
		mdnsServerMu.Lock()
		cur := mdnsServer
		mdnsServerMu.Unlock()
		if cur != nil {
			cur.SetText(gatewayTXT())
		}
	}
	services.GatewayManager.SetOnChange(refresh)
	// 注册回调之前可能已经登录了，补一次
	refresh()
}

func stopMDNS() {
	mdnsServerMu.Lock()
	srv := mdnsServer
	mdnsServer = nil
	mdnsServerMu.Unlock()
	if srv != nil {
		srv.Shutdown()
	}
}

func gatewayTXT() []string {
	// 没登录时 run_id、server_host 为空
	runId, serverHost, _ := services.GatewayManager.GetLoginInfo()
	return []string{
		"name=网关",
		"model=com.iotserv.services.gateway",
		fmt.Sprintf("mac=%s", hardwareAddr()),
		fmt.Sprintf("id=%s", config.ConfigMode.GatewayUUID),
		fmt.Sprintf("run_id=%s", runId),
		fmt.Sprintf("server_host=%s", serverHost),
		"author=Farry",
		"email=newfarry@126.com",
		"home-page=https://github.com/OpenIoTHub",
		// 键名里的 respository 是历史拼写，访问端按这个名字读，不能改
		"firmware-respository=" + info.Repository,
		fmt.Sprintf("firmware-version=%s", info.Version),
	}
}

// hardwareAddr 返回一块正在使用的网卡的 MAC 地址，作为 TXT 里的 mac。
// 列表里排在前面的往往是回环网卡（没有 MAC）和各种没在用的虚拟网卡，
// 所以优先选已启用且配了地址的；一块都没有时退而求其次，取第一块有 MAC 的。
func hardwareAddr() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Println(err)
		return "mac"
	}
	fallback := "mac"
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
			continue
		}
		if fallback == "mac" {
			fallback = iface.HardwareAddr.String()
		}
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if addrs, err := iface.Addrs(); err == nil && len(addrs) > 0 {
			return iface.HardwareAddr.String()
		}
	}
	return fallback
}
