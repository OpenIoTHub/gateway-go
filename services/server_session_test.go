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

func TestReconnectsImmediatelyAfterDisconnect(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var peers []*yamux.Session

	orig := loginServer
	loginServer = func(token string) (*yamux.Session, error) {
		n := attempts.Add(1)
		if n == 1 {
			return nil, errDial
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		accepted := make(chan net.Conn, 1)
		go func() {
			c, err := ln.Accept()
			ln.Close()
			if err != nil {
				return
			}
			accepted <- c
		}()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		peerConn := <-accepted
		cfg := yamux.DefaultConfig()
		cfg.EnableKeepAlive = false
		peer, err := yamux.Client(peerConn, cfg)
		if err != nil {
			c.Close()
			peerConn.Close()
			return nil, err
		}
		mu.Lock()
		peers = append(peers, peer)
		mu.Unlock()
		return yamux.Server(c, cfg)
	}
	t.Cleanup(func() {
		loginServer = orig
		mu.Lock()
		defer mu.Unlock()
		for _, p := range peers {
			p.Close()
		}
	})

	ss := &ServerSession{
		token: "tok",
		tokenModel: &models.TokenClaims{
			RunId: "run-1",
			Host:  "127.0.0.1",
		},
	}
	if err := ss.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ss.stop)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && attempts.Load() < 2 {
		time.Sleep(20 * time.Millisecond)
	}
	if attempts.Load() < 2 {
		t.Fatalf("登录失败后没有在退避窗口内重试，attempts=%d", attempts.Load())
	}

	// 第二次登录应已成功。关掉对端，接受循环应马上退出并再次登录，而不是等 20 秒心跳。
	waitPeer := time.Now().Add(3 * time.Second)
	var peer *yamux.Session
	for time.Now().Before(waitPeer) {
		mu.Lock()
		if len(peers) > 0 {
			peer = peers[0]
		}
		mu.Unlock()
		if peer != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if peer == nil {
		t.Fatal("没有建立起会话")
	}
	time.Sleep(200 * time.Millisecond)
	if peer.IsClosed() {
		t.Fatal("对端会话在关闭前就已经断开")
	}
	before := attempts.Load()
	peer.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && attempts.Load() <= before {
		time.Sleep(20 * time.Millisecond)
	}
	if attempts.Load() <= before {
		t.Fatalf("会话断开后没有立刻重连，attempts=%d", attempts.Load())
	}
}

func TestStopPreventsFurtherLogin(t *testing.T) {
	var attempts atomic.Int32
	orig := loginServer
	loginServer = func(string) (*yamux.Session, error) {
		attempts.Add(1)
		return nil, errDial
	}
	t.Cleanup(func() { loginServer = orig })

	ss := &ServerSession{
		token:      "tok",
		tokenModel: &models.TokenClaims{RunId: "run-2", Host: "127.0.0.1"},
	}
	if err := ss.start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	ss.stop()
	stoppedAt := attempts.Load()
	time.Sleep(300 * time.Millisecond)
	if attempts.Load() != stoppedAt {
		t.Fatalf("stop 之后仍在登录: before=%d after=%d", stoppedAt, attempts.Load())
	}
}

type dialError string

func (e dialError) Error() string { return string(e) }

const errDial = dialError("dial failed")
