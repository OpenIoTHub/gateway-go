package services

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/handle"
	"github.com/OpenIoTHub/utils/v2/models"
)

var GatewayManager = &GatewayCtl{serverSession: make(map[string]*ServerSession)}

func init() {
	handle.OnDeleteGatewayJwt = GatewayManager.ForgetServer
}

// forgetDelay 是应答 DeleteGatewayJwt 之后、断开该服务器之前留给应答送达的时间。
const forgetDelay = 500 * time.Millisecond

// GatewayCtl 管理网关登录着的全部服务器，以 token 里的 RunId 区分。
type GatewayCtl struct {
	mu            sync.RWMutex
	serverSession map[string]*ServerSession
	// order 是 RunId 的加入顺序，让 GetLoginInfo 在登录多个服务器时结果稳定
	order    []string
	onChange func()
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
	tokenModel, err := models.DecodeUnverifiedToken(token)
	if err != nil {
		return fmt.Errorf("decode token failed: %w", err)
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
	gm.mu.Unlock()
	session.stop()
	gm.notifyChange()
	return nil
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
