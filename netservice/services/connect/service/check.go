package service

import (
	"crypto/tls"
	"net"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
)

// checkTimeout 是一次端口探测最长等多久。访问端在等这个结果，探测不能无限期挂着。
const checkTimeout = time.Second

// CheckTcpUdpTls 检查端口状态，如果端口可连接则状态为0，如果不可连接则状态为其他
func CheckTcpUdpTls(connType, addr string) (int, string) {
	var c net.Conn
	var err error
	switch connType {
	case "tcp", "udp":
		c, err = net.DialTimeout(connType, addr, checkTimeout)
	case "tls":
		// 握手比建连慢，多给一些时间
		c, err = tls.DialWithDialer(&net.Dialer{Timeout: 5 * checkTimeout}, "tcp", addr, config.TLSClientConfig())
	default:
		return 1, "type not tcp,udp or tls"
	}
	if err != nil {
		return 1, err.Error()
	}
	_ = c.Close()
	return 0, ""
}
