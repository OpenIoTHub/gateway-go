package ble

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// slowAddress 连不上：fakeBackend 一直等到 ctx 到期。
const slowAddress = "00:00:00:00:00:01"

// fakeBackend 是一个内存里的控制器：一个电池服务（特征值 3 可读可通知，CCCD 4），句柄 9 读不了。
type fakeBackend struct {
	mu       sync.Mutex
	readyErr error
	scanners map[Scanner]bool
	links    []*fakeLink
	// types 是每次 Connect 收到的 addressType
	types []string
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{scanners: map[Scanner]bool{}}
}

func (f *fakeBackend) Ready() error     { return f.readyErr }
func (f *fakeBackend) Connections() int { return 3 }
func (f *fakeBackend) Active() bool     { return true }
func (f *fakeBackend) Raw() bool        { return false }

func (f *fakeBackend) StartScan(sc Scanner, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scanners[sc] = true
	return nil
}

func (f *fakeBackend) StopScan(sc Scanner) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.scanners, sc)
}

func (f *fakeBackend) scanning() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.scanners)
}

func (f *fakeBackend) advertise(adv *Advertisement) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for sc := range f.scanners {
		sc.Advertisement(adv)
	}
}

func (f *fakeBackend) Connect(ctx context.Context, address, addressType string, events LinkEvents) (Link, error) {
	f.mu.Lock()
	f.types = append(f.types, addressType)
	f.mu.Unlock()
	if address == slowAddress {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	l := &fakeLink{events: events}
	f.mu.Lock()
	f.links = append(f.links, l)
	f.mu.Unlock()
	return l, nil
}

func (f *fakeBackend) connectTypes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.types...)
}

func (f *fakeBackend) link(i int) *fakeLink {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.links[i]
}

type fakeLink struct {
	events LinkEvents

	mu         sync.Mutex
	closed     bool
	writes     []string
	subscribed map[uint16]bool
}

func (l *fakeLink) MTU() int { return 247 }

func (l *fakeLink) Services(context.Context) ([]Service, error) {
	return []Service{{
		UUID: normalizeUUID("180f"), Start: 1, End: 5,
		Characteristics: []Characteristic{{
			UUID: normalizeUUID("2a19"), Handle: 3, Properties: []string{"read", "notify"},
			Descriptors: []Descriptor{{UUID: normalizeUUID("2902"), Handle: 4}},
		}},
	}}, nil
}

func (l *fakeLink) Read(_ context.Context, handle uint16) ([]byte, error) {
	switch handle {
	case 3:
		return []byte{0x64}, nil
	case 9:
		return nil, ATTError(attReadNotPermitted, "Read not permitted")
	}
	return nil, ATTError(attInvalidHandle, "no such handle")
}

func (l *fakeLink) Write(_ context.Context, handle uint16, value []byte, withResponse bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writes = append(l.writes, string(rune('0'+handle))+":"+string(value)+":"+map[bool]string{true: "req", false: "cmd"}[withResponse])
	return nil
}

func (l *fakeLink) Subscribe(_ context.Context, handle uint16, enable, _ bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.subscribed == nil {
		l.subscribed = map[uint16]bool{}
	}
	l.subscribed[handle] = enable
	return nil
}

func (l *fakeLink) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}

func (l *fakeLink) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// open 在一对内存连接上启动 serve，返回访问端这一头（已经读掉 Success 应答）。
func open(t *testing.T, backend Backend) (net.Conn, chan error) {
	t.Helper()
	local, remote := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- serve(remote, backend) }()
	t.Cleanup(func() { local.Close() })
	_ = local.SetDeadline(time.Now().Add(20 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := m.(*models.JsonResponse); !ok || r.Code != 0 || r.Msg != "Success" || r.Result != "{}" {
		t.Fatalf("应答 = %#v", m)
	}
	return local, done
}

func send(t *testing.T, stream net.Conn, v interface{}) {
	t.Helper()
	frame, err := encodeFrame(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, stream net.Conn) map[string]interface{} {
	t.Helper()
	body, err := readFrame(stream)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("帧不是 JSON 对象: %s", body)
	}
	return m
}

// call 发一条指令并等它的应答（中间的事件丢掉）。
func call(t *testing.T, stream net.Conn, cmd map[string]interface{}) map[string]interface{} {
	t.Helper()
	send(t, stream, cmd)
	for {
		m := next(t, stream)
		if _, isEvent := m["event"]; !isEvent {
			if m["id"] != cmd["id"] && float64ID(cmd["id"]) != m["id"] {
				t.Fatalf("应答的 id = %v，期望 %v: %v", m["id"], cmd["id"], m)
			}
			return m
		}
	}
}

func float64ID(id interface{}) interface{} {
	if n, ok := id.(int); ok {
		return float64(n)
	}
	return id
}

func expectOK(t *testing.T, m map[string]interface{}) {
	t.Helper()
	if m["ok"] != true {
		t.Fatalf("期望成功: %v", m)
	}
}

func expectError(t *testing.T, m map[string]interface{}, code string) {
	t.Helper()
	if m["ok"] != false || m["error"] != code || m["message"] == "" {
		t.Fatalf("期望 %s: %v", code, m)
	}
}

func TestServeReportsUnavailableController(t *testing.T) {
	backend := newFakeBackend()
	backend.readyErr = errors.New("the Bluetooth controller is powered off")
	local, remote := net.Pipe()
	defer local.Close()
	go serve(remote, backend)
	_ = local.SetDeadline(time.Now().Add(10 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := m.(*models.JsonResponse); !ok || r.Code != 1 || r.Result != "the Bluetooth controller is powered off" {
		t.Fatalf("应答 = %#v", m)
	}
	if _, err := local.Read(make([]byte, 1)); err == nil {
		t.Fatal("控制器不可用时应当关流")
	}
}

func TestScanForwardsAdvertisements(t *testing.T) {
	backend := newFakeBackend()
	stream, _ := open(t, backend)
	expectOK(t, call(t, stream, map[string]interface{}{"id": 1, "op": "scan", "active": true}))
	if backend.scanning() != 1 {
		t.Fatal("scan 之后应当在扫描")
	}
	backend.advertise(&Advertisement{Address: "A4:C1:38:00:11:22", AddressType: AddressPublic, RSSI: -60,
		Data: []byte{0x02, 0x01, 0x06}, Connectable: true})
	adv := next(t, stream)
	if adv["event"] != "adv" || adv["address"] != "A4:C1:38:00:11:22" || adv["addressType"] != "public" ||
		adv["rssi"] != float64(-60) || adv["data"] != "020106" || adv["connectable"] != true {
		t.Fatalf("adv = %v", adv)
	}
	if _, ok := adv["scanResponse"]; ok {
		t.Fatalf("没有扫描应答时应当省略 scanResponse: %v", adv)
	}
	backend.advertise(&Advertisement{Address: "C0:00:00:00:00:01", AddressType: AddressRandom, RSSI: -80,
		Data: []byte{}, ScanResponse: []byte{0xAB}})
	adv = next(t, stream)
	if adv["data"] != "" || adv["scanResponse"] != "ab" || adv["connectable"] != false || adv["id"] != nil {
		t.Fatalf("adv = %v", adv)
	}
	// 不知道地址类型时省略 addressType
	backend.advertise(&Advertisement{Address: "C0:00:00:00:00:02", RSSI: 127, Data: []byte{0x02, 0x01, 0x06}, Connectable: true})
	adv = next(t, stream)
	if _, ok := adv["addressType"]; ok || adv["rssi"] != float64(127) {
		t.Fatalf("adv = %v", adv)
	}
	expectOK(t, call(t, stream, map[string]interface{}{"id": 2, "op": "stopScan"}))
	if backend.scanning() != 0 {
		t.Fatal("stopScan 之后不应当在扫描")
	}
	// 没在扫描时 stopScan 也成功
	expectOK(t, call(t, stream, map[string]interface{}{"id": 3, "op": "stopScan"}))
}

func TestBadRequests(t *testing.T) {
	stream, _ := open(t, newFakeBackend())
	for _, tc := range []struct {
		cmd  map[string]interface{}
		code string
	}{
		{map[string]interface{}{"id": 1, "op": "pair"}, CodeBadRequest},
		{map[string]interface{}{"id": 2}, CodeBadRequest},
		{map[string]interface{}{"id": 3, "op": "read", "conn": "1", "handle": 3}, CodeBadRequest},
		{map[string]interface{}{"id": 4, "op": "connect", "address": "AA-BB-CC-DD-EE-FF", "addressType": "public"}, CodeBadRequest},
		{map[string]interface{}{"id": 5, "op": "connect", "address": "AA:BB:CC:DD:EE:FF", "addressType": "static"}, CodeBadRequest},
		{map[string]interface{}{"id": 6, "op": "read", "conn": 1}, CodeBadRequest},
		{map[string]interface{}{"id": 7, "op": "read", "conn": 1, "handle": 3}, CodeNotConnected},
		{map[string]interface{}{"id": 8, "op": "read", "handle": 3}, CodeBadRequest},
		{map[string]interface{}{"id": 9, "op": "write", "conn": 1, "handle": 3, "value": "xyz"}, CodeBadRequest},
		{map[string]interface{}{"id": 10, "op": "subscribe", "conn": 1, "handle": 3}, CodeBadRequest},
		{map[string]interface{}{"id": 11, "op": "disconnect", "conn": 5}, CodeNotConnected},
	} {
		expectError(t, call(t, stream, tc.cmd), tc.code)
	}
	// 没有 id（或者 id 不是整数）的指令：应答里也没有 id
	send(t, stream, map[string]interface{}{"op": "scan"})
	if m := next(t, stream); m["id"] != nil || m["error"] != CodeBadRequest {
		t.Fatalf("没有 id 的指令: %v", m)
	}
	send(t, stream, map[string]interface{}{"id": "x", "op": "scan"})
	if m := next(t, stream); m["id"] != nil || m["error"] != CodeBadRequest {
		t.Fatalf("id 不是整数: %v", m)
	}
	// 可选字段的值类型不对时按缺失处理：active 按 false，照常扫描
	expectOK(t, call(t, stream, map[string]interface{}{"id": 20, "op": "scan", "active": "yes"}))
}

func TestConnectRules(t *testing.T) {
	backend := newFakeBackend()
	stream, _ := open(t, backend)
	// addressType 可以省略，交给后端决定
	expectOK(t, call(t, stream, map[string]interface{}{"id": 1, "op": "connect", "address": "A4:C1:38:00:11:22", "timeout": "soon"}))
	// 同一条流再连同一地址：busy（地址的大小写不同也是同一个）
	expectError(t, call(t, stream, map[string]interface{}{"id": 2, "op": "connect", "address": "a4:c1:38:00:11:22", "addressType": "public"}), CodeBusy)
	// 别的地址照常
	expectOK(t, call(t, stream, map[string]interface{}{"id": 3, "op": "connect", "address": "A4:C1:38:00:11:23", "addressType": "random"}))
	if types := backend.connectTypes(); len(types) != 2 || types[0] != "" || types[1] != AddressRandom {
		t.Fatalf("后端收到的 addressType = %q", types)
	}
	// 断开之后可以再连
	expectOK(t, call(t, stream, map[string]interface{}{"id": 4, "op": "disconnect", "conn": 1}))
	r := call(t, stream, map[string]interface{}{"id": 5, "op": "connect", "address": "A4:C1:38:00:11:22"})
	expectOK(t, r)
	if r["conn"] != float64(3) {
		t.Fatalf("重新连接 = %v", r)
	}
	// 对端断开之后也可以再连
	backend.link(2).events.Disconnected(0x08)
	if ev := next(t, stream); ev["event"] != "disconnected" || ev["conn"] != float64(3) {
		t.Fatalf("disconnected = %v", ev)
	}
	expectOK(t, call(t, stream, map[string]interface{}{"id": 6, "op": "connect", "address": "A4:C1:38:00:11:22"}))
	// 连接没成功（超时）的地址不算连着
	expectError(t, call(t, stream, map[string]interface{}{"id": 7, "op": "connect", "address": slowAddress, "timeout": 50}), CodeTimeout)
	expectError(t, call(t, stream, map[string]interface{}{"id": 8, "op": "connect", "address": slowAddress, "timeout": 50}), CodeTimeout)

	// 另一条流连同一地址：后端可以共用底层连接，不是 busy
	other, _ := open(t, backend)
	expectOK(t, call(t, other, map[string]interface{}{"id": 1, "op": "connect", "address": "A4:C1:38:00:11:22"}))
}

func TestWriteLimits(t *testing.T) {
	stream, _ := open(t, newFakeBackend())
	expectOK(t, call(t, stream, map[string]interface{}{"id": 1, "op": "connect", "address": "A4:C1:38:00:11:22", "addressType": "public"}))
	value := func(n int) string { return strings.Repeat("ab", n) }
	// 属性值最长 512 字节
	expectOK(t, call(t, stream, map[string]interface{}{"id": 2, "op": "write", "conn": 1, "handle": 3, "value": value(512)}))
	expectError(t, call(t, stream, map[string]interface{}{"id": 3, "op": "write", "conn": 1, "handle": 3, "value": value(513)}), CodeBadRequest)
	// 不要应答的写放不进 mtu - 3（fakeLink 的 mtu 是 247）
	expectOK(t, call(t, stream, map[string]interface{}{"id": 4, "op": "write", "conn": 1, "handle": 3, "value": value(244), "response": false}))
	expectError(t, call(t, stream, map[string]interface{}{"id": 5, "op": "write", "conn": 1, "handle": 3, "value": value(245), "response": false}), CodeBadRequest)
	// response 的类型不对时按缺省的 true：长的写照常
	expectOK(t, call(t, stream, map[string]interface{}{"id": 6, "op": "write", "conn": 1, "handle": 3, "value": value(245), "response": "no"}))
}

func TestGATTOperations(t *testing.T) {
	backend := newFakeBackend()
	stream, _ := open(t, backend)
	r := call(t, stream, map[string]interface{}{"id": 1, "op": "connect", "address": "a4:c1:38:00:11:22", "addressType": "public", "timeout": 5000})
	expectOK(t, r)
	if r["conn"] != float64(1) || r["mtu"] != float64(247) {
		t.Fatalf("connect = %v", r)
	}
	r = call(t, stream, map[string]interface{}{"id": 2, "op": "services", "conn": 1})
	expectOK(t, r)
	services, _ := r["services"].([]interface{})
	if len(services) != 1 {
		t.Fatalf("services = %v", r)
	}
	svc := services[0].(map[string]interface{})
	ch := svc["characteristics"].([]interface{})[0].(map[string]interface{})
	if svc["uuid"] != "0000180f-0000-1000-8000-00805f9b34fb" || svc["start"] != float64(1) || svc["end"] != float64(5) ||
		ch["handle"] != float64(3) || ch["descriptors"].([]interface{})[0].(map[string]interface{})["handle"] != float64(4) {
		t.Fatalf("services = %v", r)
	}

	r = call(t, stream, map[string]interface{}{"id": 3, "op": "read", "conn": 1, "handle": 3})
	expectOK(t, r)
	if r["value"] != "64" {
		t.Fatalf("read = %v", r)
	}
	r = call(t, stream, map[string]interface{}{"id": 4, "op": "read", "conn": 1, "handle": 9})
	expectError(t, r, CodeGATT)
	if r["att"] != float64(attReadNotPermitted) {
		t.Fatalf("ATT 错误码: %v", r)
	}

	// 同一条连接上的写按顺序执行；response 缺省为 true
	send(t, stream, map[string]interface{}{"id": 5, "op": "write", "conn": 1, "handle": 3, "value": "4142", "response": false})
	send(t, stream, map[string]interface{}{"id": 6, "op": "write", "conn": 1, "handle": 3, "value": "43"})
	expectOK(t, next(t, stream))
	expectOK(t, next(t, stream))
	link := backend.link(0)
	link.mu.Lock()
	writes := append([]string(nil), link.writes...)
	link.mu.Unlock()
	if len(writes) != 2 || writes[0] != "3:AB:cmd" || writes[1] != "3:C:req" {
		t.Fatalf("writes = %q", writes)
	}

	expectOK(t, call(t, stream, map[string]interface{}{"id": 7, "op": "subscribe", "conn": 1, "handle": 3, "enable": true}))
	link.events.Notification(3, []byte{0x55})
	if ev := next(t, stream); ev["event"] != "notify" || ev["conn"] != float64(1) || ev["handle"] != float64(3) || ev["value"] != "55" {
		t.Fatalf("notify = %v", ev)
	}

	expectOK(t, call(t, stream, map[string]interface{}{"id": 8, "op": "disconnect", "conn": 1}))
	if !link.isClosed() {
		t.Fatal("disconnect 之后连接应当关闭")
	}
	expectError(t, call(t, stream, map[string]interface{}{"id": 9, "op": "read", "conn": 1, "handle": 3}), CodeNotConnected)
	// 断开之后的通知不再转发
	link.events.Notification(3, []byte{0x56})
	link.events.Disconnected(0x13)
	expectOK(t, call(t, stream, map[string]interface{}{"id": 10, "op": "stopScan"}))

	// 新的连接拿到新的连接号
	r = call(t, stream, map[string]interface{}{"id": 11, "op": "connect", "address": "A4:C1:38:00:11:22", "addressType": "random"})
	if r["conn"] != float64(2) {
		t.Fatalf("第二条连接 = %v", r)
	}
}

func TestPeerDisconnect(t *testing.T) {
	backend := newFakeBackend()
	stream, _ := open(t, backend)
	expectOK(t, call(t, stream, map[string]interface{}{"id": 1, "op": "connect", "address": "A4:C1:38:00:11:22", "addressType": "public"}))
	backend.link(0).events.Disconnected(0x13)
	if ev := next(t, stream); ev["event"] != "disconnected" || ev["conn"] != float64(1) || ev["reason"] != float64(0x13) {
		t.Fatalf("disconnected = %v", ev)
	}
	// 只报告一次
	backend.link(0).events.Disconnected(0x08)
	expectError(t, call(t, stream, map[string]interface{}{"id": 2, "op": "read", "conn": 1, "handle": 3}), CodeNotConnected)
}

func TestConnectTimeout(t *testing.T) {
	stream, _ := open(t, newFakeBackend())
	start := time.Now()
	send(t, stream, map[string]interface{}{"id": 1, "op": "connect", "address": slowAddress, "addressType": "public", "timeout": 500})
	// 连接进行中，别的指令照常应答
	expectOK(t, call(t, stream, map[string]interface{}{"id": 2, "op": "scan"}))
	r := next(t, stream)
	if r["id"] != float64(1) {
		t.Fatalf("应答 = %v", r)
	}
	expectError(t, r, CodeTimeout)
	if time.Since(start) > 10*time.Second {
		t.Fatal("超时没有按 timeout 生效")
	}
}

func TestCloseStopsScanAndDisconnects(t *testing.T) {
	backend := newFakeBackend()
	stream, done := open(t, backend)
	expectOK(t, call(t, stream, map[string]interface{}{"id": 1, "op": "scan"}))
	expectOK(t, call(t, stream, map[string]interface{}{"id": 2, "op": "connect", "address": "A4:C1:38:00:11:22", "addressType": "public"}))
	stream.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("关流之后 serve 没有结束")
	}
	if backend.scanning() != 0 {
		t.Fatal("关流之后应当停止扫描")
	}
	if !backend.link(0).isClosed() {
		t.Fatal("关流之后应当断开这条流的连接")
	}
	// 关流之后的事件不会出问题
	backend.link(0).events.Notification(3, []byte{1})
	backend.link(0).events.Disconnected(0)
}

func TestProtocolErrorsCloseTheStream(t *testing.T) {
	for _, bad := range [][]byte{
		{0, 0, 0, 0},
		{0, 1, 0, 1},
		append([]byte{0, 0, 0, 3}, "[1]"...),
		append([]byte{0, 0, 0, 4}, "null"...),
	} {
		stream, done := open(t, newFakeBackend())
		if _, err := stream.Write(bad); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("帧 %q 应当是协议错误", bad)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("帧 %q 之后 serve 没有结束", bad)
		}
		if _, err := stream.Read(make([]byte, 1)); err == nil {
			t.Fatal("协议错误之后流没有被关掉")
		}
	}
}

func TestOutbox(t *testing.T) {
	o := newOutbox()
	adv := make([]byte, 1024)
	for i := 0; i < advLimit/len(adv)+50; i++ {
		frame := append([]byte(nil), adv...)
		frame[0] = byte(i)
		o.pushAdv(frame)
	}
	if !o.pushControl([]byte("reply")) {
		t.Fatal("应答应当放得进")
	}
	// 应答排在积压的 adv 前面
	if f, ok := o.pop(); !ok || string(f) != "reply" {
		t.Fatalf("第一帧 = %q", f)
	}
	// adv 只留下最新的 advLimit 字节，丢的是最早的
	f, _ := o.pop()
	if f[0] != byte(50) {
		t.Fatalf("留下的第一条 adv 是 %d", f[0])
	}
	if o.advSize > advLimit {
		t.Fatalf("adv 积压 %d 字节", o.advSize)
	}
	// 应答与事件不丢：超过上限时报告给调用方（由它关流）
	big := make([]byte, controlLimit/4)
	for i := 0; i < 4; i++ {
		if !o.pushControl(big) {
			t.Fatalf("第 %d 帧就满了", i)
		}
	}
	if o.pushControl([]byte("x")) {
		t.Fatal("超过上限时应当返回 false")
	}
	o.close()
	if _, ok := o.pop(); ok {
		t.Fatal("关闭之后还给出了帧")
	}
	if !o.pushControl([]byte("late")) {
		t.Fatal("关闭之后的帧直接丢掉，不算积满")
	}
}
