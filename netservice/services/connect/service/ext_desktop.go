//go:build !nodesktop

package service

import (
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
)

// 扩展能力 desktop：报告本机正在监听的远程桌面服务，访问端据此直接给出"远程桌面"入口。
// 数据通道还是普通的 ConnectTCP，这里只负责发现。用 -tags nodesktop 裁掉。
func init() {
	capability.Register(capability.Provider{
		ID: capability.Desktop,
		Params: func() map[string]interface{} {
			return map[string]interface{}{"endpoints": desktopEndpoints()}
		},
	})
}

const desktopHost = "127.0.0.1"

// desktopProbeTimeout：本机回环上的连接要么立刻成功要么立刻被拒，给多了只会拖慢 GetGatewayInfo。
const desktopProbeTimeout = 300 * time.Millisecond

// desktopServices 是要探测的远程桌面服务（测试会替换）。
var desktopServices = []struct {
	protocol string
	port     int
}{
	{"rdp", 3389},
	{"vnc", 5900},
}

func desktopEndpoints() []map[string]interface{} {
	found := make([]bool, len(desktopServices))
	var wg sync.WaitGroup
	for i, s := range desktopServices {
		wg.Add(1)
		go func(i, port int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(desktopHost, strconv.Itoa(port)), desktopProbeTimeout)
			if err != nil {
				return
			}
			conn.Close()
			found[i] = true
		}(i, s.port)
	}
	wg.Wait()
	endpoints := make([]map[string]interface{}, 0, len(desktopServices))
	for i, s := range desktopServices {
		if found[i] {
			endpoints = append(endpoints, map[string]interface{}{"protocol": s.protocol, "host": desktopHost, "port": s.port})
		}
	}
	return endpoints
}
