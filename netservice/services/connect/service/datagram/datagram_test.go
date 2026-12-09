package datagram

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"golang.org/x/net/ipv4"
)

func TestFrameCodec(t *testing.T) {
	v4 := netip.MustParseAddrPort("192.168.1.20:5540")
	v6 := netip.MustParseAddrPort("[fd00::1c2]:5540")
	for _, tc := range []struct {
		addr    netip.AddrPort
		payload []byte
		want    []byte
	}{
		{v4, []byte{1, 2, 3}, []byte{0, 10, 4, 192, 168, 1, 20, 0x15, 0xa4, 1, 2, 3}},
		// 空负载：帧体只有帧头
		{v4, nil, []byte{0, 7, 4, 192, 168, 1, 20, 0x15, 0xa4}},
		{v6, []byte{9}, append(append([]byte{0, 20, 6}, v6.Addr().AsSlice()...), 0x15, 0xa4, 9)},
	} {
		frame := encodeFrame(tc.addr, tc.payload)
		if !bytes.Equal(frame, tc.want) {
			t.Fatalf("encodeFrame(%v) = %x, want %x", tc.addr, frame, tc.want)
		}
		addr, payload, known, err := readFrame(bytes.NewReader(frame), make([]byte, maxBody))
		if err != nil || !known || addr != tc.addr || !bytes.Equal(payload, tc.payload) {
			t.Fatalf("readFrame(%x) = %v %x %v %v", frame, addr, payload, known, err)
		}
	}

	// 最大的负载正好把长度前缀用满
	big := make([]byte, MaxPayload)
	frame := encodeFrame(v6, big)
	if len(frame) != 2+0xffff || binary.BigEndian.Uint16(frame) != 0xffff {
		t.Fatalf("最大帧的长度 = %d", len(frame))
	}
}

func TestReadFrameErrors(t *testing.T) {
	buf := make([]byte, maxBody)
	// 不认识的地址族：整帧读掉，不算错误，后面的帧照常读
	stream := bytes.NewReader(append([]byte{0, 3, 9, 1, 2}, encodeFrame(netip.MustParseAddrPort("10.0.0.1:1"), []byte{7})...))
	if _, _, known, err := readFrame(stream, buf); err != nil || known {
		t.Fatalf("不认识的地址族: known=%v err=%v", known, err)
	}
	if addr, payload, known, err := readFrame(stream, buf); err != nil || !known || addr.Port() != 1 || !bytes.Equal(payload, []byte{7}) {
		t.Fatalf("跳过之后的帧: %v %x %v %v", addr, payload, known, err)
	}
	if _, _, _, err := readFrame(stream, buf); err != io.EOF {
		t.Fatalf("流结束: %v", err)
	}

	for _, short := range [][]byte{
		{0, 0},                    // 没有帧体
		{0, 4, 4, 10, 0, 0},       // IPv4 的帧头要 7 个字节
		{0, 6, 4, 10, 0, 0, 1, 0}, // 同上，差一个字节
		append([]byte{0, 18, 6}, make([]byte, 17)...), // IPv6 的帧头要 19 个字节
	} {
		if _, _, _, err := readFrame(bytes.NewReader(short), buf); !errors.Is(err, errShortFrame) {
			t.Fatalf("readFrame(%x) = %v, 期望 errShortFrame", short, err)
		}
	}
	// 帧体没读完流就断了
	if _, _, _, err := readFrame(bytes.NewReader([]byte{0, 9, 4, 1}), buf); err != io.ErrUnexpectedEOF {
		t.Fatalf("截断的帧: %v", err)
	}
}

func TestSendQueueDropsWhenFull(t *testing.T) {
	q := newSendQueue()
	frame := make([]byte, 64<<10)
	for i := 0; i < 10; i++ {
		q.push(frame)
	}
	// 256 KiB 的上限：只留得下 4 个 64 KiB 的帧
	for i := 0; i < 4; i++ {
		if got, ok := q.pop(); !ok || len(got) != len(frame) {
			t.Fatalf("第 %d 帧: ok=%v len=%d", i, ok, len(got))
		}
	}
	// 腾出空间之后又能放
	q.push([]byte{1})
	if got, ok := q.pop(); !ok || len(got) != 1 {
		t.Fatalf("腾出空间之后: ok=%v %x", ok, got)
	}
	done := make(chan bool)
	go func() {
		_, ok := q.pop()
		done <- ok
	}()
	q.close()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("关闭后的队列还给出了帧")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("关闭队列没有唤醒等待者")
	}
	q.push([]byte{1})
}

func TestIPv4SocketCanSendBroadcastAndMulticast(t *testing.T) {
	conn, err := listenV4(0)
	if err != nil {
		t.Skipf("不能绑定 IPv4: %v", err)
	}
	defer conn.Close()
	// 没有 SO_BROADCAST 时发往广播地址是 EACCES
	for _, to := range []string{"255.255.255.255:9", "239.255.77.77:9"} {
		if _, err := conn.WriteToUDPAddrPort([]byte("probe"), netip.MustParseAddrPort(to)); err != nil {
			t.Errorf("发往 %s: %v", to, err)
		}
	}
	if ttl, err := ipv4.NewPacketConn(conn).MulticastTTL(); err != nil || ttl != MulticastTTL {
		t.Errorf("组播 TTL = %d, %v", ttl, err)
	}
}

// start 在一对内存连接上用给定的 Config 启动 Serve，返回访问端这一头和读到的应答。
func start(t *testing.T, config string) (net.Conn, chan error, *models.JsonResponse) {
	t.Helper()
	local, remote := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(remote, &models.NewService{Type: "datagram", Config: config}) }()
	t.Cleanup(func() { local.Close() })
	_ = local.SetDeadline(time.Now().Add(20 * time.Second))
	m, err := msg.ReadMsg(local)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := m.(*models.JsonResponse)
	if !ok {
		t.Fatalf("应答 = %#v", m)
	}
	return local, done, r
}

// openWith 用给定的 Config 打开一条流，返回访问端这一头（已经读掉 Success 应答）和应答里的 IPv4 端口。
func openWith(t *testing.T, config string) (net.Conn, chan error, int) {
	t.Helper()
	stream, done, r := start(t, config)
	var result struct {
		Port *int `json:"port"`
	}
	if r.Code != 0 || r.Msg != "Success" || json.Unmarshal([]byte(r.Result), &result) != nil ||
		result.Port == nil || *result.Port < 1 || *result.Port > 65535 {
		t.Fatalf("应答 = %#v", r)
	}
	return stream, done, *result.Port
}

// open 打开一条不指定端口的流。
func open(t *testing.T) (net.Conn, chan error) {
	t.Helper()
	stream, done, _ := openWith(t, "")
	return stream, done
}

// refused 断言 Config 被拒绝：应答 Code:1、原因在 Msg、Serve 返回错误并关流。
func refused(t *testing.T, config string) *models.JsonResponse {
	t.Helper()
	stream, done, r := start(t, config)
	if r.Code != 1 || r.Msg == "" {
		t.Fatalf("Config %s 的应答 = %#v", config, r)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("Config %s: Serve 应当返回错误", config)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("Config %s: 拒绝之后 Serve 没有结束", config)
	}
	if _, err := stream.Read(make([]byte, 1)); err == nil {
		t.Fatalf("Config %s: 拒绝之后流没有被关掉", config)
	}
	return r
}

// echoPeer 是回环上的一个 UDP 对端：原样回显，并记下每个报文的来源端口。
type echoPeer struct {
	conn    *net.UDPConn
	sources chan int
}

func startEcho(t *testing.T, network, address string) *echoPeer {
	t.Helper()
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(address)))
	if err != nil {
		t.Skipf("不能绑定 %s: %v", address, err)
	}
	t.Cleanup(func() { conn.Close() })
	p := &echoPeer{conn: conn, sources: make(chan int, 64)}
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, src, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			p.sources <- int(src.Port())
			_, _ = conn.WriteToUDPAddrPort(buf[:n], src)
		}
	}()
	return p
}

func (p *echoPeer) addr() netip.AddrPort {
	return p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func roundTrip(t *testing.T, stream net.Conn, to netip.AddrPort, payload []byte) {
	t.Helper()
	if _, err := stream.Write(encodeFrame(to, payload)); err != nil {
		t.Fatal(err)
	}
	from, got, known, err := readFrame(stream, make([]byte, maxBody))
	if err != nil || !known {
		t.Fatalf("等 %v 的应答: known=%v err=%v", to, known, err)
	}
	if from != to || !bytes.Equal(got, payload) {
		t.Fatalf("应答来自 %v（%d 字节），期望 %v（%d 字节）", from, len(got), to, len(payload))
	}
}

func TestServeForwardsDatagrams(t *testing.T) {
	a := startEcho(t, "udp4", "127.0.0.1:0")
	b := startEcho(t, "udp4", "127.0.0.1:0")
	stream, done, bound := openWith(t, "")

	// 报文边界与内容原样保留；空报文也是一个报文
	for _, size := range []int{1, 2, 0, 700, 1500, 9000} {
		payload := bytes.Repeat([]byte{byte(size)}, size)
		roundTrip(t, stream, a.addr(), payload)
	}
	// 一个通道和多个目标互发，网关始终用同一个源端口
	roundTrip(t, stream, b.addr(), []byte("to b"))
	roundTrip(t, stream, a.addr(), []byte("to a again"))
	port := <-a.sources
	// 不给 port 时应答里是系统分配的那个端口
	if port != bound {
		t.Fatalf("源端口 %d，应答里的端口 %d", port, bound)
	}
	for i := 0; i < 6; i++ {
		if got := <-a.sources; got != port {
			t.Fatalf("到 a 的源端口从 %d 变成了 %d", port, got)
		}
	}
	if got := <-b.sources; got != port {
		t.Fatalf("到 b 的源端口是 %d，到 a 的是 %d", got, port)
	}

	// 对端主动发来的报文
	gateway := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))
	if _, err := b.conn.WriteToUDPAddrPort([]byte("unsolicited"), gateway); err != nil {
		t.Fatal(err)
	}
	from, got, _, err := readFrame(stream, make([]byte, maxBody))
	if err != nil || from != b.addr() || string(got) != "unsolicited" {
		t.Fatalf("主动发来的报文: %v %q %v", from, got, err)
	}

	// 不认识的地址族、发不出去的目标都不影响通道，源端口不变
	if _, err := stream.Write([]byte{0, 3, 9, 1, 2}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"203.0.113.1:9", "255.255.255.255:9", "127.0.0.1:0", "[fe80::dead:beef]:9", "[2001:db8::1]:9", "[::ffff:203.0.113.1]:9"} {
		if _, err := stream.Write(encodeFrame(netip.MustParseAddrPort(target), []byte{1, 2, 3})); err != nil {
			t.Fatal(err)
		}
	}
	roundTrip(t, stream, a.addr(), []byte("still alive"))
	if got := <-a.sources; got != port {
		t.Fatalf("发不出去的报文之后源端口从 %d 变成了 %d", port, got)
	}

	// 访问端关流：Serve 结束，套接字关闭
	stream.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("关流之后 Serve 没有结束")
	}
	probe, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(gateway))
	if err != nil {
		t.Fatalf("关流之后端口 %d 还被占着: %v", port, err)
	}
	probe.Close()
}

func TestServeIPv6(t *testing.T) {
	peer := startEcho(t, "udp6", "[::1]:0")
	stream, _ := open(t)
	roundTrip(t, stream, peer.addr(), []byte("over ipv6"))
	// 同一个通道上 IPv4 照常可用，两个地址族各有自己的套接字
	v4 := startEcho(t, "udp4", "127.0.0.1:0")
	roundTrip(t, stream, v4.addr(), []byte("over ipv4"))
}

func TestBindPort(t *testing.T) {
	for config, want := range map[string]int{
		"":                        0,
		"  ":                      0,
		"{}":                      0,
		"null":                    0,
		`{"other":1}`:             0,
		"not json":                0,
		"[4002]":                  0,
		`{"port":4002}`:           4002,
		`{"port":1}`:              1,
		`{"port":65535}`:          65535,
		`{"port":4002.0}`:         4002,
		`{"port":38900,"x":true}`: 38900,
	} {
		if got, err := bindPort(config); err != nil || got != want {
			t.Errorf("bindPort(%q) = %d, %v，期望 %d", config, got, err, want)
		}
	}
	for _, config := range []string{
		`{"port":0}`, `{"port":-1}`, `{"port":65536}`, `{"port":1e10}`, `{"port":1e400}`, `{"port":4002.5}`,
		`{"port":"4002"}`, `{"port":null}`, `{"port":true}`, `{"port":{}}`, `{"port":[4002]}`,
	} {
		if got, err := bindPort(config); err == nil {
			t.Errorf("bindPort(%q) = %d，期望错误", config, got)
		}
	}
}

// freePort 找一个 IPv4 上空着的 UDP 端口；主机有 IPv6 时 IPv6 上也要空着。
func freePort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 20; i++ {
		c4, err := net.ListenUDP("udp4", &net.UDPAddr{})
		if err != nil {
			t.Skipf("不能绑定 IPv4: %v", err)
		}
		port := c4.LocalAddr().(*net.UDPAddr).Port
		c4.Close()
		if c6, err := net.ListenUDP("udp6", &net.UDPAddr{Port: port}); err == nil {
			c6.Close()
			return port
		}
		probe, err := net.ListenUDP("udp6", &net.UDPAddr{})
		if err != nil {
			// 主机没有 IPv6
			return port
		}
		probe.Close()
	}
	t.Fatal("找不到空着的 UDP 端口")
	return 0
}

func waitDone(t *testing.T, done chan error) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("关流之后 Serve 没有结束")
	}
}

func TestServeBindsRequestedPort(t *testing.T) {
	port := freePort(t)
	config := fmt.Sprintf(`{"port":%d}`, port)
	stream, done, bound := openWith(t, config)
	if bound != port {
		t.Fatalf("应答里的端口 %d，要的是 %d", bound, port)
	}

	// 探测从这个端口发出；设备发往这个端口的报文（不一定是应答）都回到流里
	peer := startEcho(t, "udp4", "127.0.0.1:0")
	roundTrip(t, stream, peer.addr(), []byte("probe"))
	if got := <-peer.sources; got != port {
		t.Fatalf("源端口 %d，期望 %d", got, port)
	}
	if _, err := peer.conn.WriteToUDPAddrPort([]byte("push"), netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))); err != nil {
		t.Fatal(err)
	}
	if from, got, _, err := readFrame(stream, make([]byte, maxBody)); err != nil || from != peer.addr() || string(got) != "push" {
		t.Fatalf("发往绑定端口的报文: %v %q %v", from, got, err)
	}

	// IPv6 绑在同一个端口上，和 IPv4 不冲突
	if peer6, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback}); err == nil {
		defer peer6.Close()
		if _, err := peer6.WriteToUDPAddrPort([]byte("push6"), netip.AddrPortFrom(netip.IPv6Loopback(), uint16(port))); err != nil {
			t.Fatal(err)
		}
		from, got, _, err := readFrame(stream, make([]byte, maxBody))
		if err != nil || from != peer6.LocalAddr().(*net.UDPAddr).AddrPort() || string(got) != "push6" {
			t.Fatalf("发往 IPv6 绑定端口的报文: %v %q %v", from, got, err)
		}
	}

	// 同一端口的第二条流：Code:1、原因在 Msg、关流；第一条照常可用
	if r := refused(t, config); !strings.Contains(r.Msg, strconv.Itoa(port)) {
		t.Errorf("Msg 里应当有端口: %q", r.Msg)
	}
	roundTrip(t, stream, peer.addr(), []byte("still bound"))

	// 第一条流关掉之后端口空出来
	stream.Close()
	waitDone(t, done)
	again, done, bound := openWith(t, config)
	if bound != port {
		t.Fatalf("重新绑定: 应答里的端口 %d，要的是 %d", bound, port)
	}
	again.Close()
	waitDone(t, done)
}

// IPv4 上端口被别的套接字占着：Code:1。只在 IPv6 上被占着：照常成功，只是 IPv6 不可用。
func TestServeBindConflicts(t *testing.T) {
	other, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		t.Skipf("不能绑定 IPv4: %v", err)
	}
	defer other.Close()
	refused(t, fmt.Sprintf(`{"port":%d}`, other.LocalAddr().(*net.UDPAddr).Port))

	other6, err := net.ListenUDP("udp6", &net.UDPAddr{})
	if err != nil {
		t.Skipf("不能绑定 IPv6: %v", err)
	}
	defer other6.Close()
	port := other6.LocalAddr().(*net.UDPAddr).Port
	if c4, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port}); err != nil {
		t.Skipf("端口 %d 在 IPv4 上也被占着: %v", port, err)
	} else {
		c4.Close()
	}
	stream, _, bound := openWith(t, fmt.Sprintf(`{"port":%d}`, port))
	if bound != port {
		t.Fatalf("应答里的端口 %d，要的是 %d", bound, port)
	}
	// 发往 IPv6 的帧被丢弃，IPv4 照常
	if _, err := stream.Write(encodeFrame(netip.MustParseAddrPort("[::1]:9"), []byte{1})); err != nil {
		t.Fatal(err)
	}
	peer := startEcho(t, "udp4", "127.0.0.1:0")
	roundTrip(t, stream, peer.addr(), []byte("ipv4 only"))
}

func TestServeRejectsBadPort(t *testing.T) {
	for _, config := range []string{`{"port":0}`, `{"port":65536}`, `{"port":"4002"}`, `{"port":4002.5}`, `{"port":null}`} {
		refused(t, config)
	}
}

// 空串、没有 port、不是 JSON 对象的 Config 照旧：绑定系统分配的端口。
func TestServeIgnoresConfigWithoutPort(t *testing.T) {
	for _, config := range []string{"", "{}", `{"other":true}`, "not json"} {
		stream, done, _ := openWith(t, config)
		stream.Close()
		waitDone(t, done)
	}
}

func TestServeClosesOnShortFrame(t *testing.T) {
	for _, bad := range [][]byte{{0, 0}, {0, 4, 4, 10, 0, 0}} {
		stream, done := open(t)
		if _, err := stream.Write(bad); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if !errors.Is(err, errShortFrame) {
				t.Fatalf("Serve(%x) = %v", bad, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("帧 %x 之后 Serve 没有结束", bad)
		}
		if _, err := stream.Read(make([]byte, 1)); err == nil {
			t.Fatal("协议错误之后流没有被关掉")
		}
	}
}

func TestLinkLocalZones(t *testing.T) {
	c := &channel{zones: map[netip.Addr]string{}}
	ip := netip.MustParseAddr("fe80::1c2")
	// 没有收到过它的报文：每块有链路本地地址的网卡各发一份
	all := c.zonesFor(ip)
	if len(all) != len(linkLocalInterfaces()) {
		t.Fatalf("zonesFor = %v, 网卡 = %v", all, linkLocalInterfaces())
	}
	// 收到过：只用那一块
	c.learn(ip, "en7")
	if got := c.zonesFor(ip); len(got) != 1 || got[0] != "en7" {
		t.Fatalf("学到网卡之后 zonesFor = %v", got)
	}
	if got := c.zonesFor(netip.MustParseAddr("fe80::2")); len(got) != len(all) {
		t.Fatalf("别的地址不受影响: %v", got)
	}
	// 记录条数有上限
	for i := 0; i < learnedZoneLimit+10; i++ {
		c.learn(netip.AddrFrom16([16]byte{0xfe, 0x80, 14: byte(i >> 8), 15: byte(i)}), "en7")
	}
	if len(c.zones) > learnedZoneLimit {
		t.Fatalf("记录了 %d 条", len(c.zones))
	}
}
