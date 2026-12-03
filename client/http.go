package client

import (
	"fmt"
	"log"
	"net"
	"os"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/gateway-go/v2/register"
	"github.com/OpenIoTHub/gateway-go/v2/services"
	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
)

func startHTTP() {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("HTTP 服务 panic: %+v", err)
		}
	}()
	port := config.ConfigMode.HttpServicePort
	register.RegisterService("localhost-gateway-go",
		"_http._tcp",
		"local",
		"localhost",
		port,
		[]string{
			"name=gateway-go",
			fmt.Sprintf("id=gateway-go@%s", uuid.Must(uuid.NewV4()).String()),
			"home-page=" + info.Repository,
		},
		0,
		[]net.IP{net.ParseIP("127.0.0.1")},
		[]net.IP{},
	)
	// 独立运行且没有显式指定 GIN_MODE 时用 release 模式：debug 模式每次启动都往标准输出打一屏路由和告警。
	// 作为库嵌入时不动这个全局开关，它属于宿主 App
	if !IsLibrary && os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	// 页面每隔几秒读一次访问日志，这些请求不写进网关自己的日志（否则日志文件会被它们填满）
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipPaths: []string{"/api/access-log"}}), gin.Recovery())
	r.GET("/", services.GatewayManager.IndexHandler)
	r.GET("/DisplayQrHandler", services.GatewayManager.DisplayQrHandler)
	r.GET("/api/access-log", services.GatewayManager.AccessLogHandler)
	log.Printf("Http 监听端口: %d\n", port)
	if err := r.Run(fmt.Sprintf(":%d", port)); err != nil {
		log.Printf("HTTP 服务启动失败: %v", err)
	}
}
