package service

import (
	"encoding/json"
	"testing"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	gwmodels "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service/seriallist"
)

// serialList 跟着 serial 能力走：serial 带 list:true 时能请求，serial 被关掉时按未知类型应答。
func TestSerialListFollowsSerialCapability(t *testing.T) {
	withCapabilities(t, nil)
	if !seriallist.Supported || !capability.Enabled(capability.Serial) {
		if r := callService(t, "serialList", ""); r.Code != 1 || r.Result != "Unknown service type" {
			t.Fatalf("没有串口能力的平台上 serialList = %+v", r)
		}
		t.Skip("本平台不提供串口列表")
	}
	_, caps := gatewayInfo(t)
	if caps["serial"]["list"] != true {
		t.Fatalf("serial 应当带 list:true: %v", caps["serial"])
	}
	r := callService(t, "serialList", "")
	if r.Code != 0 || r.Msg != "Success" {
		t.Fatalf("serialList = %+v", r)
	}
	var reply struct {
		Ports []seriallist.Port `json:"ports"`
	}
	if err := json.Unmarshal([]byte(r.Result), &reply); err != nil || reply.Ports == nil {
		t.Fatalf("Result = %s, %v", r.Result, err)
	}

	withCapabilities(t, &gwmodels.CapabilitiesConfig{Disabled: []string{"serial"}})
	if _, caps := gatewayInfo(t); caps["serial"] != nil {
		t.Fatal("serial 被关掉后不应当列出")
	}
	if r := callService(t, "serialList", ""); r.Code != 1 || r.Result != "Unknown service type" {
		t.Fatalf("serial 被关掉后 serialList 应当按未知类型应答，得到 %+v", r)
	}
}
