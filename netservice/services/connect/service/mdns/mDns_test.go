package mdns

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/register"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// find 发起一次 mDNSFind 并返回结果。Second 为 0：不等局域网里的应答，只看手动注册的服务。
func find(t *testing.T, serviceType string) []models.MDNSResult {
	t.Helper()
	cfg, _ := json.Marshal(models.FindmDNS{Service: serviceType, Domain: "local", Second: 0})
	local, remote := net.Pipe()
	defer local.Close()
	done := make(chan error, 1)
	go func() {
		done <- FindAllmDNS(remote, &models.NewService{Type: "mDNSFind", Config: string(cfg)})
	}()
	_ = local.SetDeadline(time.Now().Add(10 * time.Second))
	raw, err := msg.ReadMsg(local)
	if err != nil {
		// 有网卡但不允许发组播的环境（某些沙箱）里浏览会失败，这不是本测试要检查的
		t.Skipf("mDNS 浏览不可用: read=%v find=%v", err, <-done)
	}
	resp, ok := raw.(*models.JsonResponse)
	if !ok || resp.Code != 0 {
		t.Fatalf("应答 = %T %+v", raw, raw)
	}
	var results []models.MDNSResult
	if err := json.Unmarshal([]byte(resp.Result), &results); err != nil {
		t.Fatalf("Result 不是 MDNSResult 数组: %v\n%s", err, resp.Result)
	}
	return results
}

func TestFindIncludesRegisteredServices(t *testing.T) {
	const instance = "mdns-test-instance"
	if err := register.RegisterService(instance, "_mdnstest._tcp", "local", "localhost", 1234,
		[]string{"name=test"}, 0, []net.IP{net.ParseIP("127.0.0.1")}, nil); err != nil {
		t.Fatal(err)
	}

	// 按类型查：返回注册的那一条
	found := false
	for _, r := range find(t, "_mdnstest._tcp") {
		if r.Instance == instance && r.Port == 1234 {
			found = true
		}
	}
	if !found {
		t.Fatal("按类型发现时没有返回手动注册的服务")
	}

	// 枚举服务类型：注册过的类型出现且只出现一次
	count := 0
	for _, r := range find(t, serviceTypeEnumeration) {
		if r.Instance == "_mdnstest._tcp.local" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("枚举服务类型时 _mdnstest._tcp 出现了 %d 次，期望 1 次", count)
	}
}

// 已有浏览在进行时，新的请求要等它结束才开始浏览。
func TestFindWaitsForRunningBrowse(t *testing.T) {
	browseMu.Lock()
	cfg, _ := json.Marshal(models.FindmDNS{Service: "_mdnstest._tcp", Domain: "local", Second: 0})
	local, remote := net.Pipe()
	defer local.Close()
	done := make(chan error, 1)
	go func() {
		done <- FindAllmDNS(remote, &models.NewService{Type: "mDNSFind", Config: string(cfg)})
	}()
	select {
	case err := <-done:
		browseMu.Unlock()
		t.Fatalf("持锁期间请求就结束了: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	browseMu.Unlock()

	_ = local.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := msg.ReadMsg(local); err != nil {
		t.Skipf("mDNS 浏览不可用: read=%v find=%v", err, <-done)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// 配置是 JSON null 时旧实现解到空指针上再解引用，直接 panic。
func TestFindRejectsBadConfigWithoutPanic(t *testing.T) {
	for _, cfg := range []string{"", "not json"} {
		local, remote := net.Pipe()
		go func() {
			buf := make([]byte, 16)
			for {
				if _, err := local.Read(buf); err != nil {
					return
				}
			}
		}()
		if err := FindAllmDNS(remote, &models.NewService{Type: "mDNSFind", Config: cfg}); err == nil {
			t.Fatalf("配置 %q 应当报错", cfg)
		}
		local.Close()
	}
}
