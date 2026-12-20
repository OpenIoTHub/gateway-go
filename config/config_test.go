package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/models"
)

// useTempConfig 让测试用一份独立的配置和配置文件路径，结束后恢复。
func useTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ConfigFileName)
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	origPath, origMode := ConfigFilePath, *ConfigMode
	ConfigFilePath = path
	*ConfigMode = models.GatewayConfig{
		GatewayUUID:       "11111111-2222-3333-4444-555555555555",
		LogConfig:         &models.LogConfig{EnableStdout: true},
		HttpServicePort:   DefaultHttpServicePort,
		LoginWithTokenMap: map[string]string{},
	}
	t.Cleanup(func() {
		ConfigFilePath = origPath
		*ConfigMode = origMode
	})
	return path
}

// 随安装包分发的配置模板（Homebrew、OpenWrt、deb/rpm 都装这一份）必须能读进来。
func TestLoadShippedTemplate(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	path := useTempConfig(t, string(template))
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if len(ConfigMode.GatewayUUID) != 36 {
		t.Fatalf("模板里没有 UUID，应当生成一个，得到 %q", ConfigMode.GatewayUUID)
	}
	if ConfigMode.HttpServicePort != DefaultHttpServicePort {
		t.Fatalf("模板里没有端口，应当用默认值，得到 %d", ConfigMode.HttpServicePort)
	}
	if ConfigMode.LogConfig == nil || !ConfigMode.LogConfig.EnableStdout {
		t.Fatalf("logconfig 没有读进来: %+v", ConfigMode.LogConfig)
	}
	if len(Tokens()) != 0 {
		t.Fatalf("模板里不应有 token: %v", Tokens())
	}
	// 生成的 UUID 要写回文件，下次启动才不会变
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "gatewayuuid: "+ConfigMode.GatewayUUID) {
		t.Fatalf("UUID 没有写回配置文件:\n%s", saved)
	}
}

// 已发布版本写出来的配置文件：升级后要原样读回，再写出去时键名不变。
func TestLoadAndSaveKeepsPublishedFormat(t *testing.T) {
	const published = `gatewayuuid: 80a1d273-1fb4-4875-90f3-0bc677b773af
logconfig:
    enablestdout: false
    logfilepath: /var/log/gateway-go.log
http_service_port: 8088
loginwithtokenmap:
    run-a: token-a
    run-b: token-b
`
	path := useTempConfig(t, published)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if ConfigMode.GatewayUUID != "80a1d273-1fb4-4875-90f3-0bc677b773af" {
		t.Fatalf("uuid = %q", ConfigMode.GatewayUUID)
	}
	if ConfigMode.LogConfig.EnableStdout || ConfigMode.LogConfig.LogFilePath != "/var/log/gateway-go.log" {
		t.Fatalf("logconfig = %+v", ConfigMode.LogConfig)
	}
	if ConfigMode.HttpServicePort != 8088 {
		t.Fatalf("port = %d", ConfigMode.HttpServicePort)
	}
	tokens := Tokens()
	if len(tokens) != 2 || tokens["run-a"] != "token-a" || tokens["run-b"] != "token-b" {
		t.Fatalf("tokens = %v", tokens)
	}

	if err := WriteConfigFile(ConfigMode, path); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != published {
		t.Fatalf("写回的配置文件与已发布的格式不一致:\n%s", saved)
	}
}

func TestLoadRejectsBrokenFileWithoutTouchingConfig(t *testing.T) {
	useTempConfig(t, "gatewayuuid: [unclosed\n")
	before := ConfigMode.GatewayUUID
	if err := Load(); err == nil {
		t.Fatal("损坏的配置文件应当报错")
	}
	if ConfigMode.GatewayUUID != before {
		t.Fatal("解析失败时不应改动当前配置")
	}
}

func TestSetAndDeleteTokenPersist(t *testing.T) {
	path := useTempConfig(t, "")
	if err := SetToken("run-1", "token-1"); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	if !strings.Contains(string(saved), "run-1: token-1") {
		t.Fatalf("token 没有写入配置文件:\n%s", saved)
	}

	if deleted, err := DeleteToken("no-such-run"); err != nil || deleted {
		t.Fatalf("删除不存在的 token: deleted=%v err=%v", deleted, err)
	}
	if deleted, err := DeleteToken("run-1"); err != nil || !deleted {
		t.Fatalf("删除 token: deleted=%v err=%v", deleted, err)
	}
	saved, _ = os.ReadFile(path)
	if strings.Contains(string(saved), "run-1") {
		t.Fatalf("token 仍在配置文件里:\n%s", saved)
	}
}

// 本地 gRPC 可能同时收到多个登录请求，并发写 token 不能崩（Go 对并发写 map 是直接终止进程）。
func TestConcurrentSetToken(t *testing.T) {
	useTempConfig(t, "")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = SetToken("run-"+string(rune('a'+i)), "token")
			_ = Tokens()
		}(i)
	}
	wg.Wait()
	if n := len(Tokens()); n != 16 {
		t.Fatalf("期望 16 个 token，得到 %d", n)
	}
}

func TestInitConfigFileCreatesMissingDirectory(t *testing.T) {
	useTempConfig(t, "")
	ConfigFilePath = filepath.Join(t.TempDir(), "nested", "dir", ConfigFileName)
	if err := InitConfigFile(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ConfigFilePath); err != nil {
		t.Fatal(err)
	}
}

func TestSetupLoggingSurvivesUnwritableLogFile(t *testing.T) {
	// 以前这里是 log.Fatalf：日志路径不可写时进程直接退出，被 procd / systemd 反复拉起
	SetupLogging(&models.LogConfig{
		EnableStdout: true,
		LogFilePath:  filepath.Join(t.TempDir(), "no-such-dir", "gateway.log"),
	})
	t.Cleanup(func() { SetupLogging(&models.LogConfig{EnableStdout: true}) })
}

// capabilities 是可选项：没配置时不能写进文件（旧版本、其他实现读的是同一个文件），配置了要原样保留。
func TestCapabilitiesAreOptionalAndPreserved(t *testing.T) {
	path := useTempConfig(t, "gatewayuuid: 11111111-2222-3333-4444-555555555555\nloginwithtokenmap: {}\n")
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if CapabilityDisabled("ssh") {
		t.Fatal("没有配置时不应当关掉任何能力")
	}
	if root, _ := FilesShare(); root != "" {
		t.Fatalf("没有配置时不应当有共享目录，得到 %q", root)
	}
	if err := SetToken("run", "token"); err != nil {
		t.Fatal(err)
	}
	if written, _ := os.ReadFile(path); strings.Contains(string(written), "capabilities") {
		t.Fatalf("没有配置 capabilities 时不应当写进文件:\n%s", written)
	}

	path = useTempConfig(t, `gatewayuuid: 11111111-2222-3333-4444-555555555555
loginwithtokenmap: {}
capabilities:
    disabled: [ssh, " Desktop "]
    files:
        root: /srv/share
        readonly: true
`)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if !CapabilityDisabled("ssh") || !CapabilityDisabled("desktop") || CapabilityDisabled("udp") {
		t.Fatal("disabled 列表没有生效")
	}
	if root, readOnly := FilesShare(); root != "/srv/share" || !readOnly {
		t.Fatalf("FilesShare = %q, %v", root, readOnly)
	}
	if err := SetToken("run", "token"); err != nil {
		t.Fatal(err)
	}
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if root, readOnly := FilesShare(); root != "/srv/share" || !readOnly || !CapabilityDisabled("ssh") {
		written, _ := os.ReadFile(path)
		t.Fatalf("写回配置文件后 capabilities 丢了:\n%s", written)
	}
}

func TestRequireP2PAuthOptionalAndPreserved(t *testing.T) {
	path := useTempConfig(t, "gatewayuuid: 11111111-2222-3333-4444-555555555555\nloginwithtokenmap: {}\n")
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if RequireP2PAuth() {
		t.Fatal("default RequireP2PAuth should be false")
	}
	if err := SetToken("run", "token"); err != nil {
		t.Fatal(err)
	}
	if written, _ := os.ReadFile(path); strings.Contains(string(written), "require_p2p_auth") {
		t.Fatalf("require_p2p_auth should be omitted when false:\n%s", written)
	}

	path = useTempConfig(t, "gatewayuuid: 11111111-2222-3333-4444-555555555555\nloginwithtokenmap: {}\nrequire_p2p_auth: true\n")
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if !RequireP2PAuth() {
		t.Fatal("expected RequireP2PAuth to be true after loading")
	}
	if err := SetToken("run", "token"); err != nil {
		t.Fatal(err)
	}
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if !RequireP2PAuth() {
		t.Fatal("RequireP2PAuth should be preserved across saves")
	}
}

func TestIPv6AuthCacheSingleUseTTLAndEviction(t *testing.T) {
	ClearIPv6AuthCache()
	origNow := ipv6AuthCache.nowFn
	t.Cleanup(func() {
		ipv6AuthCache.nowFn = origNow
		ClearIPv6AuthCache()
	})

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ipv6AuthCache.nowFn = func() time.Time { return now }

	// Single-use & wrong token rejection
	RegisterIPv6Auth("client-1", "gw-1")
	if _, ok := ConsumeIPv6Auth("wrong"); ok {
		t.Fatal("wrong token should be rejected")
	}
	gw, ok := ConsumeIPv6Auth("client-1")
	if !ok || gw != "gw-1" {
		t.Fatalf("ConsumeIPv6Auth = (%q, %v), want (gw-1, true)", gw, ok)
	}
	if _, ok := ConsumeIPv6Auth("client-1"); ok {
		t.Fatal("token must be single-use")
	}

	// 8-slot capacity evicts oldest
	for i := 0; i < 10; i++ {
		RegisterIPv6Auth(fmt.Sprintf("c-%d", i), fmt.Sprintf("g-%d", i))
	}
	if _, ok := ConsumeIPv6Auth("c-0"); ok {
		t.Fatal("c-0 should have been evicted")
	}
	if _, ok := ConsumeIPv6Auth("c-1"); ok {
		t.Fatal("c-1 should have been evicted")
	}
	if gw, ok := ConsumeIPv6Auth("c-2"); !ok || gw != "g-2" {
		t.Fatalf("c-2 should remain, got (%q, %v)", gw, ok)
	}

	// 30s TTL expiration
	RegisterIPv6Auth("exp-client", "exp-gw")
	now = now.Add(31 * time.Second)
	if _, ok := ConsumeIPv6Auth("exp-client"); ok {
		t.Fatal("expired token should be rejected")
	}
}
