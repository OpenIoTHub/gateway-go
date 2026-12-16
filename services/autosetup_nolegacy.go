//go:build go1.27 && !http2legacy

package services

import "errors"

// AutoLoginAndDisplayQRCode 在当前 Go 版本下无法编译 gRPC 客户端。
func AutoLoginAndDisplayQRCode() error {
	return errors.New("当前 Go 版本下 gRPC 依赖不可用，无法自动登录")
}
