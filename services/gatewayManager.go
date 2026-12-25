package services

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/handle"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/libp2p/go-yamux"
)

var GatewayManager = &GatewayCtl{
	serverSession:    make(map[string]*ServerSession),
	detachedByRunID:  make(map[string]map[*yamux.Session]struct{}),
	unboundDetached:  make(map[*yamux.Session]struct{}),
}

func init() {
	handle.OnDeleteGatewayJwt = GatewayManager.ForgetServer
	handle.OnTrackSession = GatewayManager.TrackSession
}

// forgetDelay 是应答 DeleteGatewayJwt 之后、断开该服务器之前留给应答送达的时间。
const forgetDelay = 500 * time.Millisecond

// GatewayCtl 管理网关登录着的全部服务器，以 token 里的 RunId 区分。
type GatewayCtl struct {
	mu              sync.RWMutex
	serverSession   map[string]*ServerSession
	detachedByRunID map[string]map[*yamux.Session]struct{}
	unboundDetached map[*yamux.Session]struct{}
	// order 是 RunId 的加入顺序，让 GetLoginInfo 在登录多个服务器时结果稳定
	order    []string
	onChange func()
}

// TrackSession 记录一个子会话 / P2P / DirectP2P / IPv6 yamux 会话，返回会话结束时的清理函数。
func (gm *GatewayCtl) TrackSession(runId string, sess *yamux.Session) func() {
	if sess == nil {
		return func() {}
	}
	gm.mu.Lock()
	if gm.detachedByRunID == nil {
		gm.detachedByRunID = make(map[string]map[*yamux.Session]struct{})
	}
	if gm.unboundDetached == nil {
		gm.unboundDetached = make(map[*yamux.Session]struct{})
	}
	if runId != "" {
		set := gm.detachedByRunID[runId]
		if set == nil {
			set = make(map[*yamux.Session]struct{})
			gm.detachedByRunID[runId] = set
		}
		set[sess] = struct{}{}
	} else {
		gm.unboundDetached[sess] = struct{}{}
	}
	gm.mu.Unlock()
	return func() {
		gm.mu.Lock()
		defer gm.mu.Unlock()
		if runId != "" {
			if set := gm.detachedByRunID[runId]; set != nil {
				delete(set, sess)
				if len(set) == 0 {
					delete(gm.detachedByRunID, runId)
				}
			}
		} else {
			delete(gm.unboundDetached, sess)
		}
	}
}

func closeYamuxGracefully(sess *yamux.Session) {
	if sess == nil {
		return
	}
	_ = sess.GoAway()
	_ = sess.Close()
}

// SetOnChange 登记一个回调，服务器列表增减之后调用（用于刷新 mDNS 里的登录信息）。
func (gm *GatewayCtl) SetOnChange(fn func()) {
	gm.mu.Lock()
	gm.onChange = fn
	gm.mu.Unlock()
}

func (gm *GatewayCtl) notifyChange() {
	gm.mu.RLock()
	fn := gm.onChange
	gm.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (gm *GatewayCtl) Loged() bool {
	gm.mu.RLock()
	defer gm.mu.RUnlock()
	return len(gm.serverSession) > 0
}

func (gm *GatewayCtl) AddServer(token string) error {
	token = strings.TrimSpace(token)
	tokenModel, err := models.DecodeUnverifiedToken(token)
	if err != nil {
		return fmt.Errorf("decode token failed: %w", err)
	}
	if strings.TrimSpace(tokenModel.RunId) == "" || strings.TrimSpace(tokenModel.Host) == "" {
		return errors.New("token lacks RunId or Host")
	}
	gm.mu.Lock()
	if _, ok := gm.serverSession[tokenModel.RunId]; ok {
		gm.mu.Unlock()
		return fmt.Errorf("runId %s already exists", tokenModel.RunId)
	}
	ss := newServerSession(token, tokenModel)
	gm.serverSession[tokenModel.RunId] = ss
	gm.order = append(gm.order, tokenModel.RunId)
	gm.mu.Unlock()
	ss.start()
	gm.notifyChange()
	return nil
}

func (gm *GatewayCtl) DelServer(runid string) error {
	gm.mu.Lock()
	session, ok := gm.serverSession[runid]
	if !ok {
		gm.mu.Unlock()
		return fmt.Errorf("gateway uuid: %s not found", runid)
	}
	delete(gm.serverSession, runid)
	for i, id := range gm.order {
		if id == runid {
			gm.order = append(gm.order[:i], gm.order[i+1:]...)
			break
		}
	}
	var detached []*yamux.Session
	if set := gm.detachedByRunID[runid]; set != nil {
		for s := range set {
			detached = append(detached, s)
		}
		delete(gm.detachedByRunID, runid)
	}
	gm.mu.Unlock()
	session.stop()
	for _, s := range detached {
		closeYamuxGracefully(s)
	}
	gm.notifyChange()
	return nil
}

// Shutdown 停止全部服务器主连接以及所有 P2P / DirectP2P / 子会话 / IPv6 直连会话。
func (gm *GatewayCtl) Shutdown() {
	autoLogin.mu.Lock()
	autoLogin.enabled = false
	autoLogin.mu.Unlock()

	gm.mu.Lock()
	servers := make([]*ServerSession, 0, len(gm.serverSession))
	for _, ss := range gm.serverSession {
		servers = append(servers, ss)
	}
	gm.serverSession = make(map[string]*ServerSession)
	gm.order = nil

	var detached []*yamux.Session
	for _, set := range gm.detachedByRunID {
		for s := range set {
			detached = append(detached, s)
		}
	}
	gm.detachedByRunID = make(map[string]map[*yamux.Session]struct{})
	for s := range gm.unboundDetached {
		detached = append(detached, s)
	}
	gm.unboundDetached = make(map[*yamux.Session]struct{})
	gm.mu.Unlock()

	for _, ss := range servers {
		ss.stop()
	}
	for _, s := range detached {
		closeYamuxGracefully(s)
	}
}

// ForgetServer 处理 DeleteGatewayJwt：用户在账号里删掉了本网关。
// 删除本地保存的该服务器 token，稍后断开它，这样网关可以被新用户重新绑定。
func (gm *GatewayCtl) ForgetServer(runId string) error {
	gm.mu.RLock()
	_, ok := gm.serverSession[runId]
	gm.mu.RUnlock()
	if !ok {
		return fmt.Errorf("runId %s not found", runId)
	}
	log.Printf("收到 DeleteGatewayJwt：删除 %s 的登录凭据", runId)
	if _, err := config.DeleteToken(runId); err != nil {
		log.Printf("保存配置文件失败: %v", err)
	}
	go func() {
		// 应答是在当前会话上发回去的，先让它送达再断开
		time.Sleep(forgetDelay)
		if err := gm.DelServer(runId); err != nil {
			return
		}
		resumeAutoLogin()
	}()
	return nil
}

// GetLoginInfo 返回最早登录的那个服务器的 RunId 和地址。
func (gm *GatewayCtl) GetLoginInfo() (gatewayUUID, serverHost string, err error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()
	for _, runId := range gm.order {
		if sess, ok := gm.serverSession[runId]; ok {
			return runId, sess.tokenModel.Host, nil
		}
	}
	return "", "", errors.New("not logged in")
}
