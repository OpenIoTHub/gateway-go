package service

import (
	"encoding/json"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// gatewayInfoSchema 是 GatewayInfo 结构的版本，只在出现不兼容的改动时递增。
const gatewayInfoSchema = 1

// startTime 是网关进程的启动时刻。
var startTime = time.Now()

// GatewayInfo 是 GetGatewayInfo 的应答（PROTOCOL.md §6.1）：网关是什么、跑在什么上、能做什么。
// 字段名是线协议的一部分。
type GatewayInfo struct {
	Schema          int                      `json:"schema"`
	Name            string                   `json:"name"`
	Version         string                   `json:"version"`
	Os              string                   `json:"os"`
	Arch            string                   `json:"arch"`
	Hostname        string                   `json:"hostname"`
	Platform        string                   `json:"platform"`
	PlatformVersion string                   `json:"platformVersion"`
	KernelVersion   string                   `json:"kernelVersion"`
	StartTime       int64                    `json:"startTime"`
	Uptime          int64                    `json:"uptime"`
	BootTime        int64                    `json:"bootTime"`
	SystemUptime    int64                    `json:"systemUptime"`
	Capabilities    []map[string]interface{} `json:"capabilities"`
}

// CurrentGatewayInfo 收集网关当前的信息与能力清单。
func CurrentGatewayInfo() *GatewayInfo {
	gi := &GatewayInfo{
		Schema:       gatewayInfoSchema,
		Name:         "gateway-go",
		Version:      info.Version,
		Os:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		StartTime:    startTime.Unix(),
		Uptime:       int64(time.Since(startTime) / time.Second),
		Capabilities: capability.List(),
	}
	gi.Hostname, _ = os.Hostname()
	fillHostInfo(gi)
	return gi
}

// GetGatewayInfo 应答网关信息与能力清单。旧网关没有这个子服务，访问端会收到 Unknown service type。
func GetGatewayInfo(stream net.Conn, service *models.NewService) error {
	defer stream.Close()
	body, err := json.Marshal(CurrentGatewayInfo())
	if err != nil {
		return err
	}
	return msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(body)})
}
