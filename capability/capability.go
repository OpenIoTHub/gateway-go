// Package capability 是网关的能力清单。
//
// 除了核心的 TCP 转发和会话管理，网关的其余能力都可以按使用场景增减：
// 编译时用 build tag 裁掉（nofiles、nodesktop、nodatagram、nomatter、noble），运行时在配置文件的 capabilities.disabled 里关掉，
// 有些能力在某些平台上本来就没有。访问端用 GetGatewayInfo 取这份清单，据此显示或隐藏功能入口。
//
// 能力 id 是线协议的一部分（PROTOCOL.md §6.1），不能改名。
package capability

import (
	"runtime"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/config"
)

const (
	STCP      = "stcp"
	UDP       = "udp"
	WS        = "ws"
	SSH       = "ssh"
	Serial    = "serial"
	MDNS      = "mdns"
	PortScan  = "portscan"
	SysStatus = "sysstatus"
	IPv6      = "ipv6"
	Multicast = "multicast"
	Tap       = "tap"
	Tun       = "tun"
	P2P       = "p2p"
	Files     = "files"
	Desktop   = "desktop"
	Datagram  = "datagram"
	Matter    = "matter"
	BLE       = "ble"
)

// Provider 描述一项能力。
type Provider struct {
	ID string
	// Available 报告这项能力此刻是否具备条件（平台支持、配置齐全）；nil 表示总是具备。
	Available func() bool
	// Params 返回写进能力清单的参数；nil 表示没有参数。
	Params func() map[string]interface{}
}

var (
	mu        sync.RWMutex
	providers []Provider
)

func init() {
	desktopOS := runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	onDesktopOS := func() bool { return desktopOS }
	for _, p := range []Provider{
		{ID: STCP},
		{ID: UDP},
		{ID: WS},
		{ID: SSH},
		{ID: Serial, Available: onDesktopOS},
		{ID: MDNS},
		{ID: PortScan},
		{ID: SysStatus, Available: func() bool { return runtime.GOOS != "ios" }},
		{ID: IPv6},
		{ID: Multicast},
		{ID: Tap, Available: onDesktopOS},
		{ID: Tun, Available: onDesktopOS},
		{ID: P2P},
	} {
		Register(p)
	}
}

// Register 登记一项能力。扩展能力在各自的 init 里调用，所以裁掉对应的文件就等于裁掉这项能力。
func Register(p Provider) {
	mu.Lock()
	defer mu.Unlock()
	for i := range providers {
		if providers[i].ID == p.ID {
			providers[i] = p
			return
		}
	}
	providers = append(providers, p)
}

// SetParams 换掉一项已登记能力的参数。内置能力的扩展请求（例如 serial 的 serialList）
// 在自己的文件里声明参数，裁掉那个文件参数也就没有了。能力还没有登记时什么都不做。
func SetParams(id string, params func() map[string]interface{}) {
	mu.Lock()
	defer mu.Unlock()
	for i := range providers {
		if providers[i].ID == id {
			providers[i].Params = params
			return
		}
	}
}

func find(id string) (Provider, bool) {
	mu.RLock()
	defer mu.RUnlock()
	for _, p := range providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

func usable(p Provider) bool {
	if config.CapabilityDisabled(p.ID) {
		return false
	}
	return p.Available == nil || p.Available()
}

// Enabled 报告某项能力当前是否提供：编译进来了、平台支持、没有被配置关掉。
func Enabled(id string) bool {
	p, ok := find(id)
	return ok && usable(p)
}

// List 返回当前提供的能力，每项是 {"id": …, 参数…}，顺序固定。
func List() []map[string]interface{} {
	mu.RLock()
	all := append([]Provider(nil), providers...)
	mu.RUnlock()
	list := make([]map[string]interface{}, 0, len(all))
	for _, p := range all {
		if !usable(p) {
			continue
		}
		item := map[string]interface{}{}
		if p.Params != nil {
			for k, v := range p.Params() {
				item[k] = v
			}
		}
		item["id"] = p.ID
		list = append(list, item)
	}
	return list
}
