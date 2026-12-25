package conn

import (
	"crypto/tls"
	"errors"
	"net"
	neturl "net/url"
	"strings"
	"time"

	gwconfig "github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/utils/v2/io"
	"golang.org/x/net/websocket"
)

// JoinWs 把流接到一个 WebSocket 目标上。ws:// 与 wss:// 都由 url 的 scheme 决定。
func JoinWs(stream net.Conn, rawURL, prot, orig string) error {
	parsed, err := neturl.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		stream.Close()
		if err != nil {
			return err
		}
		return errors.New("invalid websocket url")
	}
	if orig == "" {
		scheme := "http"
		if strings.EqualFold(parsed.Scheme, "wss") {
			scheme = "https"
		}
		orig = scheme + "://" + parsed.Host
	}
	wsCfg, err := websocket.NewConfig(rawURL, orig)
	if err != nil {
		stream.Close()
		return err
	}
	if prot != "" {
		wsCfg.Protocol = []string{prot}
	}

	hostPort := parsed.Host
	isWss := strings.EqualFold(parsed.Scheme, "wss")
	if _, _, splitErr := net.SplitHostPort(hostPort); splitErr != nil {
		if isWss {
			hostPort = net.JoinHostPort(hostPort, "443")
		} else {
			hostPort = net.JoinHostPort(hostPort, "80")
		}
	}

	deadline := time.Now().Add(dialTimeout)
	dialer := &net.Dialer{Deadline: deadline}
	var rawConn net.Conn
	if isWss {
		tlsCfg := gwconfig.TLSClientConfig()
		if tlsCfg == nil {
			tlsCfg = &tls.Config{}
		}
		if host := parsed.Hostname(); host != "" && net.ParseIP(host) == nil {
			tlsCfg.ServerName = host
		}
		rawConn, err = tls.DialWithDialer(dialer, "tcp", hostPort, tlsCfg)
	} else {
		rawConn, err = dialer.Dial("tcp", hostPort)
	}
	if err != nil {
		stream.Close()
		return err
	}
	_ = rawConn.SetDeadline(deadline)
	ws, err := websocket.NewClient(wsCfg, rawConn)
	if err != nil {
		rawConn.Close()
		stream.Close()
		return err
	}
	_ = rawConn.SetDeadline(time.Time{})
	go io.Join(stream, ws)
	return nil
}

func JoinWss(stream net.Conn, url, prot, orig string) error {
	return JoinWs(stream, url, prot, orig)
}
