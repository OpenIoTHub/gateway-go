package client

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/gateway-go/v2/register"
	"github.com/OpenIoTHub/gateway-go/v2/services"
	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
)

var (
	httpMu     sync.Mutex
	httpServer *http.Server
)

func startHTTP() {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("HTTP 服务 panic: %+v", err)
		}
	}()
	port := config.ConfigMode.HttpServicePort
	if port <= 0 {
		return
	}
	// 独立运行且没有显式指定 GIN_MODE 时用 release 模式：debug 模式每次启动都往标准输出打一屏路由和告警。
	// 作为库嵌入时不动这个全局开关，它属于宿主 App
	if !IsLibrary && os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	// 页面每隔几秒读一次访问日志，这些请求不写进网关自己的日志（否则日志文件会被它们填满）
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipPaths: []string{"/api/access-log"}}), gin.Recovery())
	r.GET("/", services.GatewayManager.IndexHandler)
	r.HEAD("/", services.GatewayManager.IndexHandler)
	r.GET("/DisplayQrHandler", services.GatewayManager.DisplayQrHandler)
	r.HEAD("/DisplayQrHandler", services.GatewayManager.DisplayQrHandler)
	r.GET("/api/access-log", services.GatewayManager.AccessLogHandler)
	r.HEAD("/api/access-log", services.GatewayManager.AccessLogHandler)

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		log.Printf("HTTP 服务启动失败: %v", err)
		return
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	register.RegisterService("localhost-gateway-go",
		"_http._tcp",
		"local",
		"localhost",
		actualPort,
		[]string{
			"name=gateway-go",
			fmt.Sprintf("id=gateway-go@%s", uuid.Must(uuid.NewV4()).String()),
			"home-page=" + info.Repository,
		},
		0,
		[]net.IP{net.ParseIP("127.0.0.1")},
		[]net.IP{},
	)
	srv := &http.Server{Handler: r}
	httpMu.Lock()
	httpServer = srv
	httpMu.Unlock()
	log.Printf("Http 监听端口: %d\n", actualPort)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP 服务失败: %v", err)
	}
}

func stopHTTP() {
	httpMu.Lock()
	srv := httpServer
	httpServer = nil
	httpMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}
