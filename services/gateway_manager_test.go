package services

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/libp2p/go-yamux"
)

func testToken(t *testing.T, runId, host string) string {
	t.Helper()
	token, err := models.GetToken(&models.LoginWithServer{
		LastId: runId,
		Server: &models.Srever{ServerHost: host, TcpPort: 1, LoginKey: "test-key"},
	}, []string{"gateway"}, 3600)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// newTestManager 返回一个不会真的连服务器的管理器，以及一份独立的配置文件。
func newTestManager(t *testing.T) (*GatewayCtl, string) {
	t.Helper()
	stubLogin(t, func(int32) (*yamux.Session, *yamux.Session, error) {
		return nil, nil, errDial
	})
	path := filepath.Join(t.TempDir(), config.ConfigFileName)
	origPath, origMode := config.ConfigFilePath, *config.ConfigMode
	config.ConfigFilePath = path
	config.ConfigMode.LoginWithTokenMap = map[string]string{}
	t.Cleanup(func() {
		config.ConfigFilePath = origPath
		*config.ConfigMode = origMode
	})
	gm := &GatewayCtl{serverSession: make(map[string]*ServerSession)}
	t.Cleanup(func() {
		for _, runId := range append([]string(nil), gm.order...) {
			_ = gm.DelServer(runId)
		}
	})
	return gm, path
}

func TestAddServerRejectsDuplicateAndBadToken(t *testing.T) {
	gm, _ := newTestManager(t)
	if gm.Loged() {
		t.Fatal("新建的管理器不应处于登录状态")
	}
	if err := gm.AddServer("not-a-jwt"); err == nil {
		t.Fatal("无效 token 应当报错")
	}
	token := testToken(t, "run-a", "a.example")
	if err := gm.AddServer(token); err != nil {
		t.Fatal(err)
	}
	if err := gm.AddServer(token); err == nil {
		t.Fatal("同一个 RunId 重复添加应当报错")
	}
	if !gm.Loged() {
		t.Fatal("添加服务器后应处于登录状态")
	}
}

// 登录了多个服务器时，二维码和 mDNS 里展示的是最早登录的那个，而且每次都一样。
func TestGetLoginInfoIsStable(t *testing.T) {
	gm, _ := newTestManager(t)
	if _, _, err := gm.GetLoginInfo(); err == nil {
		t.Fatal("未登录时应当报错")
	}
	for _, s := range []struct{ runId, host string }{
		{"run-c", "c.example"}, {"run-a", "a.example"}, {"run-b", "b.example"},
	} {
		if err := gm.AddServer(testToken(t, s.runId, s.host)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		runId, host, err := gm.GetLoginInfo()
		if err != nil || runId != "run-c" || host != "c.example" {
			t.Fatalf("第 %d 次: runId=%q host=%q err=%v", i, runId, host, err)
		}
	}
	if err := gm.DelServer("run-c"); err != nil {
		t.Fatal(err)
	}
	if runId, _, _ := gm.GetLoginInfo(); runId != "run-a" {
		t.Fatalf("删除最早的之后应当轮到下一个，得到 %q", runId)
	}
	if err := gm.DelServer("run-c"); err == nil {
		t.Fatal("删除不存在的服务器应当报错")
	}
}

func TestOnChangeFiresOnAddAndDelete(t *testing.T) {
	gm, _ := newTestManager(t)
	var changes atomic.Int32
	gm.SetOnChange(func() { changes.Add(1) })
	if err := gm.AddServer(testToken(t, "run-a", "a.example")); err != nil {
		t.Fatal(err)
	}
	if err := gm.DelServer("run-a"); err != nil {
		t.Fatal(err)
	}
	if n := changes.Load(); n != 2 {
		t.Fatalf("期望通知 2 次，得到 %d", n)
	}
}

// DeleteGatewayJwt：token 从配置文件里删掉，随后断开该服务器。
func TestForgetServerRemovesTokenAndSession(t *testing.T) {
	gm, path := newTestManager(t)
	token := testToken(t, "run-a", "a.example")
	if err := gm.AddServer(token); err != nil {
		t.Fatal(err)
	}
	if err := config.SetToken("run-a", token); err != nil {
		t.Fatal(err)
	}
	if err := config.SetToken("run-keep", "other-token"); err != nil {
		t.Fatal(err)
	}

	if err := gm.ForgetServer("no-such-run"); err == nil {
		t.Fatal("不认识的 RunId 应当报错")
	}
	if err := gm.ForgetServer("run-a"); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "run-a") || !strings.Contains(string(saved), "run-keep") {
		t.Fatalf("配置文件里应当只删掉 run-a:\n%s", saved)
	}
	// 应答送达之后才断开
	if !gm.Loged() {
		t.Fatal("应答送达之前不应断开服务器")
	}
	if !waitFor(forgetDelay+2*time.Second, func() bool { return !gm.Loged() }) {
		t.Fatal("服务器没有被断开")
	}
}
