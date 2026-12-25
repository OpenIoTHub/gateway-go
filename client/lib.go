// Package client 是网关的本地服务入口：IPv6 直连任务、本地 HTTP 扫码页、本地 gRPC 与 mDNS 广播。
// 命令行程序和嵌入网关的 App（gomobile、cgo 库）都从 Run 进来。
package client

import (
	"log"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/services"
	"github.com/OpenIoTHub/gateway-go/v2/tasks"
)

// IsLibrary 为 true 表示网关是嵌在 App 里的库。此时本地 gRPC 允许在已登录的情况下继续添加服务器。
// 命令行程序在启动时把它设为 false。
var IsLibrary = true

var runOnce sync.Once

// Run 在后台启动本地服务，立即返回。
// 重复调用是安全的：App 被系统重新拉起、重新进入前台时会再调一次，服务只启动一份。
func Run() {
	runOnce.Do(func() {
		go start()
	})
}

func start() {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("gateway-go panic:%+v", err)
		}
	}()
	tasks.RunTasks()
	go startHTTP()
	startGRPC()
}

// Shutdown 有序关闭网关：先发 mDNS goodbye，再关监听并向全部会话发送 yamux GoAway。
func Shutdown() {
	stopMDNS()
	stopGRPC()
	stopHTTP()
	tasks.StopTasks()
	services.GatewayManager.Shutdown()
}
