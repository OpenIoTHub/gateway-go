package docker

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// listTimeout 是查询本机 Docker 的最长等待时间。每次 mDNS 发现都会查一次，不能让访问端等太久。
const listTimeout = 5 * time.Second

// GetContainersInfo 获取当前主机上所有Docker容器的信息
func GetContainersInfo() (client.ContainerListResult, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return client.ContainerListResult{}, fmt.Errorf("failed to create docker client: %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()

	// 获取容器列表（包括停止的容器）
	return cli.ContainerList(ctx, client.ContainerListOptions{
		All: true,
	})
}

// GetContainersServices 把发布了 TCP 端口的容器作为 http 服务列出来。
func GetContainersServices() (rst []models.MDNSResult) {
	clr, err := GetContainersInfo()
	if err != nil {
		return []models.MDNSResult{}
	}
	return containersToServices(clr.Items)
}

func containersToServices(items []container.Summary) (rst []models.MDNSResult) {
	for _, item := range items {
		// 只有发布到宿主机的端口才访问得到；没发布端口的容器（包括已停止的）不列出
		port := 0
		for _, portInfo := range item.Ports {
			if portInfo.Type == "tcp" && portInfo.PublicPort != 0 {
				port = int(portInfo.PublicPort)
			}
		}
		if port == 0 {
			continue
		}
		name := "Docker Service"
		if len(item.Names) > 0 {
			name = strings.ReplaceAll(item.Names[0], "/", "")
		}
		rst = append(rst, models.MDNSResult{
			Instance: item.ID,
			Service:  "_http._tcp",
			Domain:   "local",
			HostName: "localhost",
			Port:     port,
			Text:     []string{fmt.Sprintf("name=%s", name), fmt.Sprintf("id=%s", item.ID)},
			TTL:      0,
			AddrIPv4: []net.IP{net.ParseIP("127.0.0.1")},
			AddrIPv6: []net.IP{},
		})
	}
	return rst
}
