package services

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/libp2p/go-yamux"
)

// sessionPair 在本机回环上建立一对 yamux 会话：gateway 是网关这一侧（Server），peer 是服务器那一侧。
func sessionPair() (gateway, peer *yamux.Session, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		ln.Close()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	peerConn, ok := <-accepted
	if !ok {
		c.Close()
		return nil, nil, errDial
	}
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	peer, err = yamux.Client(peerConn, cfg)
	if err != nil {
		c.Close()
		peerConn.Close()
		return nil, nil, err
	}
	gateway, err = yamux.Server(c, cfg)
	if err != nil {
		peer.Close()
		c.Close()
		return nil, nil, err
	}
	return gateway, peer, nil
}

// stubLogin 替换 loginServer，测试结束时恢复，并关掉期间建立的全部对端会话。
func stubLogin(t *testing.T, fn func(attempt int32) (*yamux.Session, *yamux.Session, error)) (attempts *atomic.Int32, firstPeer func() *yamux.Session) {
	t.Helper()
	attempts = new(atomic.Int32)
	var mu sync.Mutex
	var peers []*yamux.Session
	orig := loginServer
	loginServer = func(string) (*yamux.Session, error) {
		gateway, peer, err := fn(attempts.Add(1))
		if peer != nil {
			mu.Lock()
			peers = append(peers, peer)
			mu.Unlock()
		}
		return gateway, err
	}
	t.Cleanup(func() {
		loginServer = orig
		mu.Lock()
		defer mu.Unlock()
		for _, p := range peers {
			p.Close()
		}
	})
	return attempts, func() *yamux.Session {
		mu.Lock()
		defer mu.Unlock()
		if len(peers) == 0 {
			return nil
		}
		return peers[0]
	}
}

func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

func TestReconnectsImmediatelyAfterDisconnect(t *testing.T) {
	attempts, firstPeer := stubLogin(t, func(attempt int32) (*yamux.Session, *yamux.Session, error) {
		if attempt == 1 {
			return nil, nil, errDial
		}
		return sessionPair()
	})

	ss := newServerSession("tok", &models.TokenClaims{RunId: "run-1", Host: "127.0.0.1"})
	// 下面的会话会维持 200ms 以上，把"稳定"的门槛降到它以下
	ss.stableAfter = 100 * time.Millisecond
	ss.start()
	t.Cleanup(ss.stop)

	if !waitFor(5*time.Second, func() bool { return attempts.Load() >= 2 }) {
		t.Fatalf("登录失败后没有在退避窗口内重试，attempts=%d", attempts.Load())
	}

	// 第二次登录应已成功。关掉对端，接受循环应马上退出并再次登录，而不是等 20 秒心跳。
	if !waitFor(3*time.Second, func() bool { return firstPeer() != nil }) {
		t.Fatal("没有建立起会话")
	}
	peer := firstPeer()
	time.Sleep(200 * time.Millisecond)
	if peer.IsClosed() {
		t.Fatal("对端会话在关闭前就已经断开")
	}
	before := attempts.Load()
	peer.Close()

	// 稳定工作过的会话断开后不走退避（最短 1 秒），所以半秒内就该看到下一次登录
	if !waitFor(500*time.Millisecond, func() bool { return attempts.Load() > before }) {
		t.Fatalf("会话断开后没有立刻重连，attempts=%d", attempts.Load())
	}
}

// 服务器接受连接后马上断开（例如 token 已被删除）：必须退避，不能空转着不停重连。
func TestBacksOffWhenSessionDropsRightAfterLogin(t *testing.T) {
	attempts, _ := stubLogin(t, func(int32) (*yamux.Session, *yamux.Session, error) {
		gateway, peer, err := sessionPair()
		if err == nil {
			peer.Close()
		}
		return gateway, peer, err
	})

	ss := newServerSession("tok", &models.TokenClaims{RunId: "run-3", Host: "127.0.0.1"})
	ss.start()
	t.Cleanup(ss.stop)

	// 退避序列是 1s、2s：2.5 秒内应当是第 0、1 秒两次登录，第 3 秒那次还没到
	time.Sleep(2500 * time.Millisecond)
	if n := attempts.Load(); n < 2 || n > 3 {
		t.Fatalf("2.5 秒内登录了 %d 次，期望 2 次（退避 1s、2s）", n)
	}
}

func TestStopPreventsFurtherLogin(t *testing.T) {
	attempts, _ := stubLogin(t, func(int32) (*yamux.Session, *yamux.Session, error) {
		return nil, nil, errDial
	})

	ss := newServerSession("tok", &models.TokenClaims{RunId: "run-2", Host: "127.0.0.1"})
	ss.start()
	time.Sleep(50 * time.Millisecond)
	ss.stop()
	stoppedAt := attempts.Load()
	time.Sleep(300 * time.Millisecond)
	if attempts.Load() != stoppedAt {
		t.Fatalf("stop 之后仍在登录: before=%d after=%d", stoppedAt, attempts.Load())
	}
}

// stop 可以在 start 之前调用（AddServer 与 DelServer 并发时会出现），不能 panic。
func TestStopBeforeStart(t *testing.T) {
	attempts, _ := stubLogin(t, func(int32) (*yamux.Session, *yamux.Session, error) {
		return nil, nil, errDial
	})
	ss := newServerSession("tok", &models.TokenClaims{RunId: "run-4", Host: "127.0.0.1"})
	ss.stop()
	ss.start()
	time.Sleep(100 * time.Millisecond)
	if n := attempts.Load(); n != 0 {
		t.Fatalf("stop 之后 start 仍然登录了 %d 次", n)
	}
}

type dialError string

func (e dialError) Error() string { return string(e) }

const errDial = dialError("dial failed")
