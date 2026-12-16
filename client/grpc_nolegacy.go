//go:build go1.27 && !http2legacy

package client

import (
	"log"
	"os"
	"strconv"
)

// GRpcPort 是本地 gRPC（GatewayLoginManager）的监听端口，也是 mDNS 里广播的端口。
// 可以用环境变量 GatewayGrpcPort 改掉（同一台机器上跑多个网关时用），与其他实现的网关一致。
var GRpcPort = 55443

const grpcPortEnv = "GatewayGrpcPort"

func grpcPort() int {
	value := os.Getenv(grpcPortEnv)
	if value == "" {
		return GRpcPort
	}
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 {
		log.Printf("忽略无效的 %s=%q", grpcPortEnv, value)
		return GRpcPort
	}
	return port
}

// LoginManager 保留原来的导出类型，外部代码在升级到当前 Go 版本时仍可编译。
type LoginManager struct{}

func startGRPC() {
	log.Printf("当前 Go 版本下 gRPC 依赖不可用，跳过本地 gRPC 服务")
}
