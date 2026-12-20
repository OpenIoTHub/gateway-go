package tasks

import (
	"net"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/models"
	utilsmodels "github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/libp2p/go-yamux"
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

func TestIPv6OutboundDirectAuthAndRequireP2PAuth(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() { config.SetRequireP2PAuth(origRequire) })

	ln := listenLoopback6(t)
	port := ln.Addr().(*net.TCPAddr).Port

	// With RequireP2PAuth=true, empty AuthToken must not dial.
	config.SetRequireP2PAuth(true)
	ipv6Dial(models.Ipv6ClientHandleTask{Ipv6AddrIp: "::1", Ipv6AddrPort: port})
	_ = ln.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if c, err := ln.Accept(); err == nil {
		c.Close()
		t.Fatal("empty AuthToken should not dial when RequireP2PAuth=true")
	}

	// With non-empty AuthToken, gateway sends DirectAuth(clientToken) and upgrades to yamux.
	const clientTok = "0123456789abcdef0123456789abcdef"
	go ipv6Dial(models.Ipv6ClientHandleTask{
		Ipv6AddrIp:   "::1",
		Ipv6AddrPort: port,
		AuthToken:    clientTok,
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
	resp, ok := hello.(*utilsmodels.JsonResponse)
	if !ok || resp.Code != 0 || resp.Msg != "DirectAuth" || resp.Result != clientTok {
		t.Fatalf("unexpected outbound DirectAuth: %+v", hello)
	}
	_ = conn.SetDeadline(time.Time{})
	clientSess, err := yamux.Client(conn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer clientSess.Close()
	if _, err := clientSess.Ping(); err != nil {
		t.Fatalf("yamux ping failed: %v", err)
	}
}

func TestIPv6InboundDirectAuthAndCompat(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() {
		config.SetRequireP2PAuth(origRequire)
		config.ClearIPv6AuthCache()
	})

	t.Run("valid DirectAuth returns DirectAuthOk and upgrades to yamux; replay rejected", func(t *testing.T) {
		config.ClearIPv6AuthCache()
		config.SetRequireP2PAuth(true)
		const clientTok = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		const gwTok = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		config.RegisterIPv6Auth(clientTok, gwTok)

		local, remote := net.Pipe()
		defer local.Close()
		go ipv6ClientHandle(remote)

		_ = local.SetDeadline(time.Now().Add(5 * time.Second))
		if err := msg.WriteMsg(local, &utilsmodels.JsonResponse{Code: 0, Msg: "DirectAuth", Result: clientTok}); err != nil {
			t.Fatal(err)
		}
		reply, err := msg.ReadMsg(local)
		if err != nil {
			t.Fatal(err)
		}
		resp, ok := reply.(*utilsmodels.JsonResponse)
		if !ok || resp.Code != 0 || resp.Msg != "DirectAuthOk" || resp.Result != gwTok {
			t.Fatalf("unexpected reply: %+v", reply)
		}
		_ = local.SetDeadline(time.Time{})
		sess, err := yamux.Client(local, yamux.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if _, err := sess.Ping(); err != nil {
			t.Fatalf("yamux ping failed: %v", err)
		}

		// Replay of same single-use token must fail!
		local2, remote2 := net.Pipe()
		defer local2.Close()
		go ipv6ClientHandle(remote2)
		_ = local2.SetDeadline(time.Now().Add(2 * time.Second))
		_ = msg.WriteMsg(local2, &utilsmodels.JsonResponse{Code: 0, Msg: "DirectAuth", Result: clientTok})
		if _, err := local2.Read(make([]byte, 1)); err == nil {
			t.Fatal("replayed DirectAuth token should be rejected")
		}
	})

	t.Run("wrong DirectAuth token rejected even when RequireP2PAuth=false", func(t *testing.T) {
		config.ClearIPv6AuthCache()
		config.SetRequireP2PAuth(false)
		config.RegisterIPv6Auth("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")

		local, remote := net.Pipe()
		defer local.Close()
		go ipv6ClientHandle(remote)
		_ = local.SetDeadline(time.Now().Add(2 * time.Second))
		_ = msg.WriteMsg(local, &utilsmodels.JsonResponse{Code: 0, Msg: "DirectAuth", Result: "cccccccccccccccccccccccccccccccc"})
		if _, err := local.Read(make([]byte, 1)); err == nil {
			t.Fatal("wrong DirectAuth token should close connection")
		}
	})

	t.Run("legacy empty JsonResponse allowed when RequireP2PAuth=false and rejected when true", func(t *testing.T) {
		config.SetRequireP2PAuth(false)
		local, remote := net.Pipe()
		defer local.Close()
		go ipv6ClientHandle(remote)
		_ = local.SetDeadline(time.Now().Add(5 * time.Second))
		if err := msg.WriteMsg(local, &utilsmodels.JsonResponse{}); err != nil {
			t.Fatal(err)
		}
		_ = local.SetDeadline(time.Time{})
		sess, err := yamux.Client(local, yamux.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if _, err := sess.Ping(); err != nil {
			t.Fatalf("legacy yamux ping failed: %v", err)
		}

		config.SetRequireP2PAuth(true)
		local2, remote2 := net.Pipe()
		defer local2.Close()
		go ipv6ClientHandle(remote2)
		_ = local2.SetDeadline(time.Now().Add(2 * time.Second))
		_ = msg.WriteMsg(local2, &utilsmodels.JsonResponse{})
		if _, err := local2.Read(make([]byte, 1)); err == nil {
			t.Fatal("legacy empty JsonResponse should be rejected when RequireP2PAuth=true")
		}
	})
}
