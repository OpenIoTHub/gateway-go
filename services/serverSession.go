package services

import (
	"log"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/netservice/handle"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/login"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/libp2p/go-yamux"
)

const (
	reconnectMin = time.Second
	reconnectMax = 20 * time.Second
	probeEvery   = 20 * time.Second
)

// loginServer 建立到服务器的 yamux 会话。测试可以替换它。
var loginServer = login.LoginServer

type ServerSession struct {
	token      string
	tokenModel *models.TokenClaims

	mu      sync.Mutex
	session *yamux.Session
	stopped bool
	quit    chan struct{}
}

func (ss *ServerSession) stop() {
	ss.mu.Lock()
	if ss.stopped {
		ss.mu.Unlock()
		return
	}
	ss.stopped = true
	close(ss.quit)
	sess := ss.session
	ss.session = nil
	ss.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
}

func (ss *ServerSession) start() error {
	ss.quit = make(chan struct{})
	go ss.run()
	return nil
}

func (ss *ServerSession) isStopped() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.stopped
}

// adopt 把新会话装上。调用方保证同一时刻只有一个 run 循环。
// 若已经 stop，返回 false，调用方负责关闭 sess。
func (ss *ServerSession) adopt(sess *yamux.Session) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.stopped {
		return false
	}
	if old := ss.session; old != nil && old != sess {
		_ = old.Close()
	}
	ss.session = sess
	return true
}

// release 卸下仍然是当前会话的 sess 并关闭它。
func (ss *ServerSession) release(sess *yamux.Session) {
	ss.mu.Lock()
	if ss.session == sess {
		ss.session = nil
	}
	ss.mu.Unlock()
	_ = sess.Close()
}

func (ss *ServerSession) run() {
	backoff := reconnectMin
	for {
		if ss.isStopped() {
			return
		}
		log.Printf("开始(重新)连接: %s @ %s", ss.tokenModel.RunId, ss.tokenModel.Host)
		sess, err := loginServer(ss.token)
		if ss.isStopped() {
			if sess != nil {
				_ = sess.Close()
			}
			return
		}
		if err != nil {
			log.Printf("登录失败，%s 后重试: %v", backoff, err)
			if !ss.sleep(backoff) {
				return
			}
			backoff *= 2
			if backoff > reconnectMax {
				backoff = reconnectMax
			}
			continue
		}
		backoff = reconnectMin
		if !ss.adopt(sess) {
			_ = sess.Close()
			return
		}
		log.Printf("login OK! (%s @ %s)", ss.tokenModel.RunId, ss.tokenModel.Host)
		done := make(chan struct{})
		go ss.probe(sess, done)
		ss.serve(sess)
		close(done)
		log.Printf("会话断开，准备重连: %s @ %s", ss.tokenModel.RunId, ss.tokenModel.Host)
		ss.release(sess)
	}
}

func (ss *ServerSession) serve(sess *yamux.Session) {
	for {
		if ss.isStopped() {
			return
		}
		stream, err := sess.AcceptStream()
		if err != nil {
			log.Printf("接受流失败: %v", err)
			return
		}
		go handle.HandleStream(stream, ss.token)
	}
}

// probe 每隔 20 秒发一次 yamux Ping。失败就关掉会话，让 serve 退出并触发重连。
func (ss *ServerSession) probe(sess *yamux.Session, done <-chan struct{}) {
	ticker := time.NewTicker(probeEvery)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ss.quit:
			return
		case <-ticker.C:
			if _, err := sess.Ping(); err != nil {
				log.Printf("会话探活失败: %v", err)
				_ = sess.Close()
				return
			}
		}
	}
}

func (ss *ServerSession) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ss.quit:
		return false
	case <-timer.C:
		return true
	}
}
