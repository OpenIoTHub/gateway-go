package tasks

import (
	"net"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/models"
	utilsmodels "github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

func listenLoopback6(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skipf("本机没有 IPv6 回环: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func TestIPv6DialConnectsAndSendsHello(t *testing.T) {
	ln := listenLoopback6(t)
	go ipv6Dial(models.Ipv6ClientHandleTask{
		Ipv6AddrIp:   "::1",
		Ipv6AddrPort: ln.Addr().(*net.TCPAddr).Port,
	})

	_ = ln.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello, err := msg.ReadMsg(conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hello.(*utilsmodels.JsonResponse); !ok {
		t.Fatalf("首条消息应为 JsonResponse，得到 %T", hello)
	}
}

// 访问端没有公网 IPv6 时上报的地址是空的。旧实现把空地址交给 DialTCP，等于连本机的那个端口。
func TestIPv6DialIgnoresUnusableAddress(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	for _, ip := range []string{"", "not-an-ip", "127.0.0.1"} {
		ipv6Dial(models.Ipv6ClientHandleTask{Ipv6AddrIp: ip, Ipv6AddrPort: port})
	}
	ipv6Dial(models.Ipv6ClientHandleTask{Ipv6AddrIp: "::1", Ipv6AddrPort: 0})

	_ = ln.SetDeadline(time.Now().Add(300 * time.Millisecond))
	if conn, err := ln.Accept(); err == nil {
		conn.Close()
		t.Fatal("不可用的地址不应触发连接")
	}
}

// 直连进来却不发首条消息的连接要被超时关掉，不能一直占着。
func TestIPv6ClientHandleRequiresHello(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	done := make(chan struct{})
	go func() {
		ipv6ClientHandle(remote)
		close(done)
	}()
	// 对端直接断开：处理协程应当马上结束
	local.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("对端断开后处理协程没有结束")
	}
}
