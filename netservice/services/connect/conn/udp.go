package conn

import (
	"net"
	"strconv"

	"github.com/OpenIoTHub/utils/v2/io"
)

// JoinUDP 把流接到一个 UDP 目标上。
// 目标可以是 IPv4、IPv6 地址或主机名：旧实现用 net.ParseIP 加 "udp4"，
// 主机名会被解析成空地址，结果是悄悄连到了网关本机的同一端口。
func JoinUDP(stream net.Conn, ip string, port int) error {
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	// UDP 的"连接"不会真的探测对端，没法像 TCP 那样在 IPv4/IPv6 之间自动选通的那个，
	// 所以主机名优先按 IPv4 解析（内网设备几乎都是），只有 IPv6 的目标才走 IPv6
	c, err := net.DialTimeout("udp4", addr, dialTimeout)
	if err != nil {
		c, err = net.DialTimeout("udp", addr, dialTimeout)
	}
	if err != nil {
		stream.Close()
		return err
	}
	go io.Join(stream, c)
	return nil
}
