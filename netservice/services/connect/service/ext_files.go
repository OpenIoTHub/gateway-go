//go:build !nofiles

package service

import (
	"net"
	"os"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/files"
	"github.com/OpenIoTHub/utils/v2/models"
)

// 扩展能力 files：配置了共享目录（capabilities.files.root）且该目录存在才提供。用 -tags nofiles 裁掉。
func init() {
	capability.Register(capability.Provider{
		ID: capability.Files,
		Available: func() bool {
			root, _ := config.FilesShare()
			if root == "" {
				return false
			}
			st, err := os.Stat(root)
			return err == nil && st.IsDir()
		},
		Params: func() map[string]interface{} {
			_, readOnly := config.FilesShare()
			return map[string]interface{}{"readonly": readOnly}
		},
	})
	RegisterExtension("files", capability.Files, func(stream net.Conn, service *models.NewService) error {
		root, readOnly := config.FilesShare()
		share := &files.Share{Root: root, ReadOnly: readOnly}
		return share.Serve(stream, service.Config)
	})
}
