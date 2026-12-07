package mdns

import (
	"context"
	"net"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const mdnsPort = 5353

var (
	mdnsGroupIPv4 = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: mdnsPort}
	mdnsGroupIPv6 = &net.UDPAddr{IP: net.ParseIP("ff02::fb"), Port: mdnsPort}
)

// queryRepeatAfter：浏览时间够长时，隔这么久再问一次，照顾丢包。
const queryRepeatAfter = time.Second

// queryEveryInterface 在浏览期间，从每一块可组播的网卡上各发一次对 service 的 PTR 查询，
// 用套接字选项（IP_MULTICAST_IF / IPV6_MULTICAST_IF）指定网卡。
//
// zeroconf 自己发查询时靠报文的控制消息指定网卡，这在有些系统的有些网卡上发不出去
// （macOS 的回环网卡、Windows）。这里的查询和它的一样从 5353 端口发出，是普通的组播查询：
// 应答照常以组播回来，由 zeroconf 的监听套接字接收，所以结果仍然只有一个来源。
func queryEveryInterface(ctx context.Context, service, domain string) {
	if domain == "" {
		domain = "local"
	}
	question := new(dns.Msg)
	question.SetQuestion(dns.Fqdn(service+"."+domain), dns.TypePTR)
	question.Id = 0
	question.RecursionDesired = false
	packet, err := question.Pack()
	if err != nil {
		return
	}
	sendQuery(packet)
	select {
	case <-ctx.Done():
	case <-time.After(queryRepeatAfter):
		sendQuery(packet)
	}
}

// sendQuery 把 packet 在每块网卡上组播一次。哪块网卡上发不出去就少那一块。
func sendQuery(packet []byte) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return
	}
	// 绑定组播地址时，Go 实际绑定的是通配地址，并打开端口复用：可以和 zeroconf 的套接字共用 5353
	if conn, err := net.ListenUDP("udp4", mdnsGroupIPv4); err == nil {
		p := ipv4.NewPacketConn(conn)
		_ = p.SetMulticastTTL(255)
		_ = p.SetMulticastLoopback(true)
		for i := range ifaces {
			if !multicastCapable(&ifaces[i], false) || p.SetMulticastInterface(&ifaces[i]) != nil {
				continue
			}
			_, _ = conn.WriteToUDP(packet, mdnsGroupIPv4)
		}
		conn.Close()
	}
	if conn, err := net.ListenUDP("udp6", mdnsGroupIPv6); err == nil {
		p := ipv6.NewPacketConn(conn)
		_ = p.SetMulticastHopLimit(255)
		_ = p.SetMulticastLoopback(true)
		for i := range ifaces {
			if !multicastCapable(&ifaces[i], true) || p.SetMulticastInterface(&ifaces[i]) != nil {
				continue
			}
			_, _ = conn.WriteToUDP(packet, mdnsGroupIPv6)
		}
		conn.Close()
	}
}

// multicastCapable 报告网卡是否已启用、支持组播，并且有这个地址族的地址。
func multicastCapable(ifi *net.Interface, v6 bool) bool {
	if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 {
		return false
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if ok && (ipNet.IP.To4() == nil) == v6 {
			return true
		}
	}
	return false
}
