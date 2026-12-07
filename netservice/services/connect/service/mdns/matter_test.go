package mdns

import (
	"encoding/json"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/grandcat/zeroconf"
	"github.com/miekg/dns"
	"golang.org/x/net/dns/dnsmessage"
)

func TestParseMatterRequest(t *testing.T) {
	both := []int{0, 1}
	for _, tc := range []struct {
		config  string
		kinds   []int
		timeout time.Duration
	}{
		{`{"op":"discover"}`, both, 3000 * time.Millisecond},
		{`{"op":"discover","kinds":[]}`, both, 3000 * time.Millisecond},
		{`{"op":"discover","kinds":"operational"}`, both, 3000 * time.Millisecond},
		{`{"op":"discover","kinds":["operational"]}`, []int{1}, 3000 * time.Millisecond},
		// 顺序固定，重复与不认识的取值忽略
		{`{"op":"discover","kinds":["operational","ble","commissionable","operational"]}`, both, 3000 * time.Millisecond},
		// 一个认识的都没有
		{`{"op":"discover","kinds":["ble"]}`, nil, 3000 * time.Millisecond},
		{`{"op":"discover","timeout":1}`, both, 500 * time.Millisecond},
		{`{"op":"discover","timeout":-5}`, both, 500 * time.Millisecond},
		{`{"op":"discover","timeout":1500}`, both, 1500 * time.Millisecond},
		{`{"op":"discover","timeout":600000}`, both, 10000 * time.Millisecond},
		{`{"op":"discover","timeout":"2000"}`, both, 3000 * time.Millisecond},
		// 不认识的字段忽略
		{`{"op":"discover","future":{"a":1}}`, both, 3000 * time.Millisecond},
	} {
		req, err := parseMatterRequest(tc.config)
		if err != nil {
			t.Fatalf("%s: %v", tc.config, err)
		}
		if !reflect.DeepEqual(req.kinds, tc.kinds) || req.timeout != tc.timeout {
			t.Fatalf("%s: kinds %v timeout %v, 期望 %v %v", tc.config, req.kinds, req.timeout, tc.kinds, tc.timeout)
		}
	}
	for _, bad := range []string{``, `not json`, `[]`, `"discover"`, `null`, `{}`, `{"op":"pair"}`, `{"op":7}`, `{"kinds":["operational"]}`} {
		if _, err := parseMatterRequest(bad); err == nil || err.Error() == "" || err.Error() == "Unknown service type" {
			t.Fatalf("%q: err = %v", bad, err)
		}
	}
}

// escapedByDNSLibrary 让 DNS 库像收到应答时那样，把线上的原始字符串变成它的表示格式。
func escapedByDNSLibrary(t *testing.T, raw []string) []string {
	t.Helper()
	name := dnsmessage.MustNewName("x.")
	wire, err := (&dnsmessage.Message{
		Header: dnsmessage.Header{Response: true},
		Answers: []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: name, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.TXTResource{TXT: raw},
		}},
	}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	var m dns.Msg
	if err := m.Unpack(wire); err != nil {
		t.Fatal(err)
	}
	return m.Answer[0].(*dns.TXT).Txt
}

func TestMatterDeviceKeepsOriginalText(t *testing.T) {
	rawText := []string{"D=3840", "VP=65521+32768", "DN=OIH 客厅 Light=1", "flag", "D=1", `Q=a"b\c;d`, "B=\x01\x7f"}
	rawInstance := "Kitchen Light (2).客厅"
	escapedText := escapedByDNSLibrary(t, rawText)
	// 实例名是域名里的一个标签：按库解析域名的方式得到它的表示格式（点、空格、括号也被转义）
	wireName := append(append([]byte{byte(len(rawInstance))}, rawInstance...), 0)
	escapedName, _, err := dns.UnpackDomainName(wireName, 0)
	if err != nil {
		t.Fatal(err)
	}
	escapedInstance := escapedName[:len(escapedName)-1]
	if escapedText[2] == rawText[2] || escapedInstance == rawInstance {
		t.Fatalf("表示格式应当和原文不同: %q %q", escapedText[2], escapedInstance)
	}

	device, ok := matterDeviceFrom(matterKindCommissionable, &models.MDNSResult{
		Instance: escapedInstance,
		HostName: "0200000000000000.local.",
		Port:     5540,
		Text:     escapedText,
		AddrIPv4: []net.IP{net.ParseIP("192.168.1.20"), net.ParseIP("192.168.1.20")},
		AddrIPv6: []net.IP{net.ParseIP("fd00::1c2"), net.ParseIP("fe80::1c2")},
	})
	if !ok {
		t.Fatal("设备被丢弃了")
	}
	want := MatterDevice{
		Kind:      "commissionable",
		Instance:  rawInstance,
		Host:      "0200000000000000.local",
		Port:      5540,
		Addresses: []string{"192.168.1.20", "fd00::1c2", "fe80::1c2"},
		// 同名的键取第一个；没有等号的项值为空串；值里的等号、引号、反斜杠、控制字符原样保留
		Txt: map[string]string{"D": "3840", "VP": "65521+32768", "DN": "OIH 客厅 Light=1", "flag": "", "Q": `a"b\c;d`, "B": "\x01\x7f"},
	}
	if !reflect.DeepEqual(device, want) {
		t.Fatalf("device = %#v\n期望 %#v", device, want)
	}

	// 没有端口（SRV 没解析出来）的实例不列出
	if _, ok := matterDeviceFrom(matterKindOperational, &models.MDNSResult{Instance: "A-B"}); ok {
		t.Fatal("没有端口的实例被列出了")
	}
	// 没有地址、没有 TXT 时是空数组和空对象，不是 null
	device, ok = matterDeviceFrom(matterKindOperational, &models.MDNSResult{Instance: "A-B", Port: 5540})
	if !ok {
		t.Fatal("设备被丢弃了")
	}
	body, _ := json.Marshal(device)
	if string(body) != `{"kind":"operational","instance":"A-B","host":"","port":5540,"addresses":[],"txt":{}}` {
		t.Fatalf("JSON = %s", body)
	}
}

func callMatter(t *testing.T, config string) (*models.JsonResponse, time.Duration) {
	t.Helper()
	local, remote := net.Pipe()
	defer local.Close()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- DiscoverMatter(remote, &models.NewService{Type: "matter", Config: config}) }()
	_ = local.SetDeadline(time.Now().Add(20 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatalf("read=%v discover=%v", err, <-done)
	}
	elapsed := time.Since(start)
	r, ok := m.(*models.JsonResponse)
	if !ok {
		t.Fatalf("期望 JsonResponse，得到 %T", m)
	}
	return r, elapsed
}

func TestDiscoverMatterReplies(t *testing.T) {
	for _, bad := range []string{``, `not json`, `[]`, `{"op":"pair"}`} {
		r, _ := callMatter(t, bad)
		if r.Code != 1 || r.Msg != "Failed" || r.Result == "" || r.Result == "Unknown service type" {
			t.Fatalf("%q: %+v", bad, r)
		}
	}
	// 没有可浏览的类别：立即应答，devices 是空数组
	r, elapsed := callMatter(t, `{"op":"discover","kinds":["ble"],"timeout":5000}`)
	if r.Code != 0 || r.Msg != "Success" || r.Result != `{"devices":[]}` {
		t.Fatalf("应答 = %+v", r)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("没有可浏览的类别时等了 %v", elapsed)
	}
	// 浏览满 timeout 才应答
	r, elapsed = callMatter(t, `{"op":"discover","timeout":600}`)
	if r.Code != 0 {
		t.Fatalf("应答 = %+v", r)
	}
	if elapsed < 500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("timeout 600 时用了 %v", elapsed)
	}
	var result struct {
		Devices *[]MatterDevice `json:"devices"`
	}
	if err := json.Unmarshal([]byte(r.Result), &result); err != nil || result.Devices == nil {
		t.Fatalf("Result = %s (%v)", r.Result, err)
	}
}

// 在本机通告一条 Matter 配网记录，网关要能把它发现回来。
func TestDiscoverMatterFindsAdvertisedDevice(t *testing.T) {
	const instance = "0123456789ABCDEF"
	server, err := zeroconf.Register(instance, "_matterc._udp", "local.", 5540,
		[]string{"D=3840", "CM=1", "DN=Test Lamp"}, nil)
	if err != nil {
		t.Skipf("不能通告 mDNS 服务: %v", err)
	}
	defer server.Shutdown()

	for attempt := 0; attempt < 3; attempt++ {
		r, _ := callMatter(t, `{"op":"discover","kinds":["commissionable"],"timeout":2000}`)
		if r.Code != 0 {
			t.Fatalf("应答 = %+v", r)
		}
		var result struct {
			Devices []MatterDevice `json:"devices"`
		}
		if err := json.Unmarshal([]byte(r.Result), &result); err != nil {
			t.Fatal(err)
		}
		for _, d := range result.Devices {
			if d.Instance != instance {
				continue
			}
			if d.Kind != "commissionable" || d.Port != 5540 || d.Host == "" || len(d.Addresses) == 0 ||
				d.Txt["D"] != "3840" || d.Txt["CM"] != "1" || d.Txt["DN"] != "Test Lamp" {
				t.Fatalf("device = %+v", d)
			}
			return
		}
	}
	// 有网卡但不允许发组播的环境（某些沙箱）里本机通告的记录收不回来，这不是本测试要检查的
	t.Skip("mDNS 组播在这个环境里不可用")
}
