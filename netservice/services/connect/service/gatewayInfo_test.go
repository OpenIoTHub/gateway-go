package service

import (
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	gwmodels "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// withCapabilities 临时换掉配置里的 capabilities。
func withCapabilities(t *testing.T, c *gwmodels.CapabilitiesConfig) {
	t.Helper()
	orig := config.ConfigMode.Capabilities
	config.ConfigMode.Capabilities = c
	t.Cleanup(func() { config.ConfigMode.Capabilities = orig })
}

func callService(t *testing.T, serviceType, cfg string) *models.JsonResponse {
	t.Helper()
	local, remote := net.Pipe()
	defer local.Close()
	go ServiceHdl(remote, &models.NewService{Type: serviceType, Config: cfg})
	_ = local.SetDeadline(time.Now().Add(10 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := m.(*models.JsonResponse)
	if !ok {
		t.Fatalf("期望 JsonResponse，得到 %T", m)
	}
	return r
}

type infoReply struct {
	Schema       int                      `json:"schema"`
	Name         string                   `json:"name"`
	Os           string                   `json:"os"`
	Arch         string                   `json:"arch"`
	StartTime    int64                    `json:"startTime"`
	Uptime       *int64                   `json:"uptime"`
	Capabilities []map[string]interface{} `json:"capabilities"`
}

func gatewayInfo(t *testing.T) (infoReply, map[string]map[string]interface{}) {
	t.Helper()
	r := callService(t, "GetGatewayInfo", "")
	if r.Code != 0 || r.Msg != "Success" {
		t.Fatalf("应答 = %+v", r)
	}
	var reply infoReply
	if err := json.Unmarshal([]byte(r.Result), &reply); err != nil {
		t.Fatalf("Result 不是 JSON: %v\n%s", err, r.Result)
	}
	byID := map[string]map[string]interface{}{}
	for _, c := range reply.Capabilities {
		id, _ := c["id"].(string)
		if id == "" {
			t.Fatalf("能力没有 id: %v", c)
		}
		byID[id] = c
	}
	return reply, byID
}

func TestGatewayInfo(t *testing.T) {
	withCapabilities(t, nil)
	reply, caps := gatewayInfo(t)
	if reply.Schema != 1 || reply.Name != "gateway-go" || reply.Os != runtime.GOOS || reply.Arch != runtime.GOARCH {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.StartTime == 0 || reply.StartTime > time.Now().Unix() || reply.Uptime == nil {
		t.Fatalf("启动时间不对: %+v", reply)
	}
	for _, id := range []string{"stcp", "udp", "ws", "ssh", "mdns", "portscan", "sysstatus", "ipv6", "multicast", "p2p", "desktop", "datagram", "matter"} {
		if _, ok := caps[id]; !ok {
			t.Errorf("默认应当提供 %s", id)
		}
	}
	// 没有配置共享目录就没有 files
	if _, ok := caps["files"]; ok {
		t.Error("没有配置共享目录时不应当列出 files")
	}
	if _, ok := caps["desktop"]["endpoints"].([]interface{}); !ok {
		t.Errorf("desktop 的 endpoints 应当是数组: %v", caps["desktop"])
	}
	if caps["datagram"]["broadcast"] != true || caps["datagram"]["multicast"] != true || caps["datagram"]["bind"] != true {
		t.Errorf("datagram 应当声明 broadcast、multicast 与 bind: %v", caps["datagram"])
	}
}

func TestDisabledCapabilitiesAreNotListedNorServed(t *testing.T) {
	withCapabilities(t, &gwmodels.CapabilitiesConfig{Disabled: []string{"sysstatus", "desktop", "portscan"}})
	_, caps := gatewayInfo(t)
	for _, id := range []string{"sysstatus", "desktop", "portscan"} {
		if _, ok := caps[id]; ok {
			t.Errorf("%s 已被关掉，不应当出现在清单里", id)
		}
	}
	if _, ok := caps["udp"]; !ok {
		t.Error("没有被关掉的能力应当还在")
	}
	for _, serviceType := range []string{"GetSystemStatus", "scanPort"} {
		r := callService(t, serviceType, `{"Host":"127.0.0.1","StartPort":1,"EndPort":2}`)
		if r.Code != 1 || r.Result != "Unknown service type" {
			t.Errorf("%s 被关掉后应当按未知类型应答，得到 %+v", serviceType, r)
		}
	}
}

// datagram 与 matter 各自可以关掉：关掉的不列出，请求按未知类型应答；另一个不受影响。
func TestDatagramAndMatterCanBeDisabled(t *testing.T) {
	withCapabilities(t, &gwmodels.CapabilitiesConfig{Disabled: []string{"matter"}})
	_, caps := gatewayInfo(t)
	if _, ok := caps["matter"]; ok {
		t.Error("matter 已被关掉，不应当出现在清单里")
	}
	if _, ok := caps["datagram"]; !ok {
		t.Error("datagram 没有被关掉，应当还在")
	}
	if r := callService(t, "matter", `{"op":"discover","kinds":["ble"]}`); r.Code != 1 || r.Result != "Unknown service type" {
		t.Errorf("matter 被关掉后应当按未知类型应答，得到 %+v", r)
	}
	if r := callService(t, "datagram", ""); r.Code != 0 || !strings.HasPrefix(r.Result, `{"port":`) {
		t.Errorf("datagram = %+v", r)
	}
	// Config 原样交给 datagram
	if r := callService(t, "datagram", `{"port":"4002"}`); r.Code != 1 || r.Msg == "" {
		t.Errorf("datagram 的 port 不是整数: %+v", r)
	}

	withCapabilities(t, &gwmodels.CapabilitiesConfig{Disabled: []string{"datagram"}})
	_, caps = gatewayInfo(t)
	if _, ok := caps["datagram"]; ok {
		t.Error("datagram 已被关掉，不应当出现在清单里")
	}
	if r := callService(t, "datagram", ""); r.Code != 1 || r.Result != "Unknown service type" {
		t.Errorf("datagram 被关掉后应当按未知类型应答，得到 %+v", r)
	}
	// 没有可浏览的类别：立即应答空的 devices
	if r := callService(t, "matter", `{"op":"discover","kinds":["ble"]}`); r.Code != 0 || r.Result != `{"devices":[]}` {
		t.Errorf("matter = %+v", r)
	}
	if r := callService(t, "matter", `{"op":"pair"}`); r.Code != 1 || r.Msg != "Failed" || r.Result == "Unknown service type" {
		t.Errorf("不认识的 op: %+v", r)
	}
}

func TestFilesCapabilityFollowsConfig(t *testing.T) {
	withCapabilities(t, nil)
	if r := callService(t, "files", `{"op":"list","path":"/"}`); r.Code != 1 || r.Result != "Unknown service type" {
		t.Fatalf("没有共享目录时 files 应当按未知类型应答，得到 %+v", r)
	}

	withCapabilities(t, &gwmodels.CapabilitiesConfig{Files: &gwmodels.FilesConfig{Root: t.TempDir(), ReadOnly: true}})
	_, caps := gatewayInfo(t)
	if readonly, ok := caps["files"]["readonly"].(bool); !ok || !readonly {
		t.Fatalf("files 能力 = %v", caps["files"])
	}
	if r := callService(t, "files", `{"op":"list","path":"/"}`); r.Code != 0 {
		t.Fatalf("list = %+v", r)
	}
	if r := callService(t, "files", `{"op":"mkdir","path":"/x"}`); r.Code != 3 {
		t.Fatalf("只读共享下 mkdir 应当是 3，得到 %+v", r)
	}

	withCapabilities(t, &gwmodels.CapabilitiesConfig{
		Disabled: []string{"files"},
		Files:    &gwmodels.FilesConfig{Root: t.TempDir()},
	})
	if _, caps := gatewayInfo(t); caps["files"] != nil {
		t.Fatal("files 被关掉后不应当列出")
	}
}

func TestDesktopEndpointsAreProbed(t *testing.T) {
	withCapabilities(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()

	orig := desktopServices
	desktopServices = []struct {
		protocol string
		port     int
	}{{"rdp", closedPort}, {"vnc", ln.Addr().(*net.TCPAddr).Port}}
	defer func() { desktopServices = orig }()

	_, caps := gatewayInfo(t)
	endpoints, _ := caps["desktop"]["endpoints"].([]interface{})
	if len(endpoints) != 1 {
		t.Fatalf("endpoints = %v", endpoints)
	}
	e, _ := endpoints[0].(map[string]interface{})
	if e["protocol"] != "vnc" || e["host"] != "127.0.0.1" || int(e["port"].(float64)) != ln.Addr().(*net.TCPAddr).Port {
		t.Fatalf("endpoint = %v", e)
	}
}

// 旧网关对 GetGatewayInfo 的应答就是这一条；新网关对真正不认识的类型也必须保持它。
func TestUnknownServiceTypeReplyIsUnchanged(t *testing.T) {
	r := callService(t, "NoSuchService", "")
	if r.Code != 1 || r.Msg != "Failed" || r.Result != "Unknown service type" {
		t.Fatalf("应答 = %+v", r)
	}
}
