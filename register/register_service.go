// Package register 保存手动注册的服务：它们不在局域网里广播，只在访问端做 mDNS 发现时附带返回。
// 嵌入本网关的 App 用它把自己内置的服务（文件管理页面等）暴露给访问端。
package register

import (
	"net"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/utils/docker"
	"github.com/OpenIoTHub/utils/v2/models"
)

var registeredServices = make([]models.MDNSResult, 0)
var registeredServicesLock sync.RWMutex

// RegisterService  注册mdns服务，TODO扫描端口并注册
//
// 同一个 instance + service + domain 再次注册时替换原来那条：
// App 重新进入前台、或者宿主和本库各注册一遍时，访问端不应该看到重复的条目。
func RegisterService(instance, service, domain, hostname string, port int, text []string, TTL uint32, AddrIPv4, AddrIPv6 []net.IP) (err error) {
	entry := models.MDNSResult{
		Instance: instance,
		Service:  service,
		Domain:   domain,
		HostName: hostname,
		Port:     port,
		Text:     text,
		TTL:      TTL,
		AddrIPv4: AddrIPv4,
		AddrIPv6: AddrIPv6,
	}
	registeredServicesLock.Lock()
	defer registeredServicesLock.Unlock()
	for i, existing := range registeredServices {
		if existing.Instance == instance && existing.Service == service && existing.Domain == domain {
			registeredServices[i] = entry
			return nil
		}
	}
	registeredServices = append(registeredServices, entry)
	return nil
}

// GetRegisteredServices 返回手动注册的服务，加上本机 Docker 里发布了端口的容器。
func GetRegisteredServices() (services []models.MDNSResult) {
	registeredServicesLock.RLock()
	tmp := make([]models.MDNSResult, len(registeredServices))
	copy(tmp, registeredServices)
	registeredServicesLock.RUnlock()
	// 查询 Docker 可能要等上几秒，不占着锁
	return append(tmp, docker.GetContainersServices()...)
}
