package client

import (
	"strings"
	"testing"
)

func TestGrpcPortFromEnv(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want int
	}{
		{"", GRpcPort},
		{"50000", 50000},
		{"not-a-port", GRpcPort},
		{"0", GRpcPort},
		{"70000", GRpcPort},
	} {
		t.Setenv(grpcPortEnv, tc.env)
		if got := grpcPort(); got != tc.want {
			t.Errorf("%s=%q: 端口 = %d，期望 %d", grpcPortEnv, tc.env, got, tc.want)
		}
	}
}

// mDNS 的 TXT 记录是 App 发现网关时读的，键名不能变。
func TestGatewayTXTKeys(t *testing.T) {
	keys := make(map[string]bool)
	for _, kv := range gatewayTXT() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("TXT 条目不是 key=value: %q", kv)
		}
		keys[key] = true
	}
	for _, key := range []string{
		"name", "model", "mac", "id", "run_id", "server_host",
		"author", "email", "home-page", "firmware-respository", "firmware-version",
	} {
		if !keys[key] {
			t.Errorf("TXT 里缺少 %s", key)
		}
	}
}
