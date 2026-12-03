package conn

import (
	"net"

	"github.com/OpenIoTHub/utils/v2/io"
	"golang.org/x/net/websocket"
)

// JoinWs 把流接到一个 WebSocket 目标上。ws:// 与 wss:// 都由 url 的 scheme 决定。
func JoinWs(stream net.Conn, url, prot, orig string) error {
	config, err := websocket.NewConfig(url, orig)
	if err != nil {
		stream.Close()
		return err
	}
	if prot != "" {
		config.Protocol = []string{prot}
	}
	config.Dialer = &net.Dialer{Timeout: dialTimeout}
	ws, err := websocket.DialConfig(config)
	if err != nil {
		stream.Close()
		return err
	}
	go io.Join(stream, ws)
	return nil
}

func JoinWss(stream net.Conn, url, prot, orig string) error {
	return JoinWs(stream, url, prot, orig)
}
