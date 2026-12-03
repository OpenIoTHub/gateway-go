package docker

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestGetContainersInfo(t *testing.T) {
	got, err := GetContainersInfo()
	if err != nil {
		t.Skipf("本机没有可用的 Docker: %v", err)
	}
	for _, info := range got.Items {
		t.Logf("%+v", info)
	}
}

func TestContainersToServices(t *testing.T) {
	services := containersToServices([]container.Summary{
		{
			ID:    "published",
			Names: []string{"/web"},
			// 发布的端口后面跟着一个没发布的：旧实现会被后者覆盖成 0
			Ports: []container.PortSummary{
				{PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
				{PrivatePort: 9000, Type: "tcp"},
				{PrivatePort: 53, PublicPort: 5353, Type: "udp"},
			},
		},
		{ID: "unpublished", Names: []string{"/db"}, Ports: []container.PortSummary{{PrivatePort: 5432, Type: "tcp"}}},
		{ID: "stopped", Names: []string{"/old"}},
	})
	if len(services) != 1 {
		t.Fatalf("只有发布了 TCP 端口的容器才应列出，得到 %d 条: %+v", len(services), services)
	}
	got := services[0]
	if got.Instance != "published" || got.Port != 8080 {
		t.Fatalf("得到 %+v", got)
	}
	if len(got.Text) == 0 || got.Text[0] != "name=web" {
		t.Fatalf("Text = %v", got.Text)
	}
}
