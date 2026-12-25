package conn

import (
	"crypto/tls"
	"net"
	"strconv"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/utils/v2/io"
)

func JoinTCP(stream net.Conn, ip string, port int) error {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), dialTimeout)
	if err != nil {
		stream.Close()
		return err
	}
	go io.Join(stream, c)
	return nil
}

func JoinSTCP(stream net.Conn, ip string, port int) error {
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)), config.TLSClientConfig())
	if err != nil {
		stream.Close()
		return err
	}
	go io.Join(stream, c)
	return nil
}
