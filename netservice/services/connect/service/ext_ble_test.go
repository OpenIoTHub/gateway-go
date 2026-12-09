//go:build !noble

package service

import (
	"testing"

	gwmodels "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/ble"
)

// ble 只在有可用控制器时列出，带 connections 与 active；被配置关掉时不列出，请求按未知类型应答。
func TestBLECapabilityFollowsController(t *testing.T) {
	withCapabilities(t, nil)
	_, caps := gatewayInfo(t)
	if !ble.Available() {
		if caps["ble"] != nil {
			t.Fatalf("没有可用的蓝牙控制器时不应当列出 ble: %v", caps["ble"])
		}
	} else {
		if caps["ble"]["connections"] != float64(ble.Connections()) || caps["ble"]["active"] != ble.Active() {
			t.Fatalf("ble 的参数 = %v", caps["ble"])
		}
		// raw 只在 data 确实是原始字节时报，否则省略（缺省 false）
		if raw, ok := caps["ble"]["raw"]; ble.Raw() != ok || (ok && raw != true) {
			t.Fatalf("ble 的 raw = %v, ble.Raw() = %v", caps["ble"], ble.Raw())
		}
	}

	withCapabilities(t, &gwmodels.CapabilitiesConfig{Disabled: []string{"ble"}})
	if _, caps := gatewayInfo(t); caps["ble"] != nil {
		t.Fatal("ble 被关掉后不应当列出")
	}
	if r := callService(t, "ble", ""); r.Code != 1 || r.Result != "Unknown service type" {
		t.Fatalf("ble 被关掉后应当按未知类型应答，得到 %+v", r)
	}
}
