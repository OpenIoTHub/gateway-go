package services

import (
	"log"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/utils/qr"
	utils_models "github.com/OpenIoTHub/utils/v2/models"
)

const (
	autoLoginRetryMin = 5 * time.Second
	autoLoginRetryMax = 5 * time.Minute
)

// autoLogin 记录"没有任何 token 时向管理后端领取一个"这件事的状态。
// 只有以配置文件方式启动才启用：用 -t 指定 token 或作为库嵌入 App 时，登录由调用方决定。
var autoLogin struct {
	mu      sync.Mutex
	enabled bool
	running bool
}

// StartWithToken 用命令行给出的 token 登录。登录在后台进行，失败会自动重试。
func StartWithToken(token string) {
	if err := GatewayManager.AddServer(token); err != nil {
		log.Printf("登录失败: %v，请重新登录", err)
		return
	}
	log.Println("已添加服务器，正在登录")
}

// StartWithConfigFile 按配置文件登录其中保存的全部服务器；一个都没有时向管理后端领取。
func StartWithConfigFile() {
	log.Println("使用的配置文件位置：", config.ConfigFilePath)
	if err := config.Load(); err != nil {
		log.Println(err)
		return
	}
	config.SetupLogging(config.ConfigMode.LogConfig)

	autoLogin.mu.Lock()
	autoLogin.enabled = true
	autoLogin.mu.Unlock()

	tokens := config.Tokens()
	if len(tokens) == 0 {
		resumeAutoLogin()
		return
	}
	for _, token := range tokens {
		if err := GatewayManager.AddServer(token); err != nil {
			log.Printf("添加服务器失败: %v", err)
			continue
		}
		tokenModel, err := utils_models.DecodeUnverifiedToken(token)
		if err != nil {
			log.Printf("解析token失败: %v", err)
			continue
		}
		if err := qr.DisplayQRCodeById(tokenModel.RunId, tokenModel.Host); err != nil {
			log.Printf("显示二维码失败: %v", err)
		}
	}
}

// resumeAutoLogin 在没有登录任何服务器时，后台向管理后端领取 token，直到成功或者已经通过别的途径登录。
// 开机时网络往往还没通（路由器上尤其如此），所以失败之后要一直重试，而不是只试一次。
func resumeAutoLogin() {
	autoLogin.mu.Lock()
	if !autoLogin.enabled || autoLogin.running {
		autoLogin.mu.Unlock()
		return
	}
	autoLogin.running = true
	autoLogin.mu.Unlock()

	go func() {
		defer func() {
			autoLogin.mu.Lock()
			autoLogin.running = false
			autoLogin.mu.Unlock()
		}()
		wait := autoLoginRetryMin
		for {
			// 等待期间可能已经有人通过本地 gRPC 注入了 token
			if GatewayManager.Loged() {
				return
			}
			err := AutoLoginAndDisplayQRCode()
			if err == nil {
				return
			}
			log.Printf("自动登录失败，%s 后重试: %v", wait, err)
			time.Sleep(wait)
			wait *= 2
			if wait > autoLoginRetryMax {
				wait = autoLoginRetryMax
			}
		}
	}()
}
