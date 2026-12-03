package service

import (
	"net"
	"sync"

	"github.com/OpenIoTHub/utils/v2/models"
)

// Handler 处理一条 NewService 流；实现负责关闭流。
type Handler func(stream net.Conn, service *models.NewService) error

type extension struct {
	capability string
	handler    Handler
}

var (
	extensionsMu sync.RWMutex
	extensions   = map[string]extension{}
)

// RegisterExtension 登记一个扩展子服务：serviceType 是 NewService.Type，capabilityID 是它所属的能力。
// 扩展能力在自己的文件里用 init 登记；用 build tag 不编译那个文件，网关就没有这项能力。
func RegisterExtension(serviceType, capabilityID string, handler Handler) {
	extensionsMu.Lock()
	defer extensionsMu.Unlock()
	extensions[serviceType] = extension{capability: capabilityID, handler: handler}
}

func findExtension(serviceType string) (extension, bool) {
	extensionsMu.RLock()
	defer extensionsMu.RUnlock()
	ext, ok := extensions[serviceType]
	return ext, ok
}
