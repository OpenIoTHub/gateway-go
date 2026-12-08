package datagram

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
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
	conn, err := listenV4()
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

// open 在一对内存连接上启动 Serve，返回访问端这一头（已经读掉 Success 应答）。
func open(t *testing.T) (net.Conn, chan error) {
	t.Helper()
	local, remote := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(remote, &models.NewService{Type: "datagram"}) }()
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
	stream, done := open(t)

	// 报文边界与内容原样保留；空报文也是一个报文
	for _, size := range []int{1, 2, 0, 700, 1500, 9000} {
		payload := bytes.Repeat([]byte{byte(size)}, size)
		roundTrip(t, stream, a.addr(), payload)
	}
	// 一个通道和多个目标互发，网关始终用同一个源端口
	roundTrip(t, stream, b.addr(), []byte("to b"))
	roundTrip(t, stream, a.addr(), []byte("to a again"))
	port := <-a.sources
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
