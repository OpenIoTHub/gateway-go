package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/OpenIoTHub/gateway-go/v2/models"
	uuid "github.com/satori/go.uuid"
	"gopkg.in/yaml.v3"
)

// WriteConfigFile 将配置写入指定路径的文件
func WriteConfigFile(ConfigMode *models.GatewayConfig, path string) error {
	mu.Lock()
	defer mu.Unlock()
	return writeLocked(ConfigMode, path)
}

func writeLocked(cfg *models.GatewayConfig, path string) error {
	configByte, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config failed: %w", err)
	}
	if err := os.WriteFile(path, configByte, 0644); err != nil {
		return fmt.Errorf("write config file failed: %w", err)
	}
	return nil
}

// InitConfigFile 在 ConfigFilePath 生成配置文件模板。
// 成功时向标准输出打印 "config created"（Homebrew 的 formula 测试依赖这句话）。
func InitConfigFile() error {
	dir := filepath.Dir(ConfigFilePath)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
	}
	if err := WriteConfigFile(ConfigMode, ConfigFilePath); err != nil {
		return fmt.Errorf("写入配置文件模板出错，请检查本程序是否具有写入权限，或者手动创建配置文件: %w", err)
	}
	fmt.Println("config created")
	return nil
}

// Load 读取 ConfigFilePath 到 ConfigMode，文件里没有的项保持默认值。
// 文件里没有网关 UUID 时生成一个并写回；写回失败只记日志（影响的是下次启动时 UUID 是否稳定）。
func Load() error {
	content, err := os.ReadFile(ConfigFilePath)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	mu.Lock()
	defer mu.Unlock()
	// 解到副本上：文件内容有问题时不动当前配置
	loaded := *ConfigMode
	loaded.LoginWithTokenMap = nil
	// 清空后再解：这样才分得清 UUID 是文件里的，还是进程启动时随机生成的默认值
	loaded.GatewayUUID = ""
	loaded.Capabilities = nil
	loaded.RequireP2PAuth = false
	if ConfigMode.LogConfig != nil {
		logConfig := *ConfigMode.LogConfig
		loaded.LogConfig = &logConfig
	}
	if err := yaml.Unmarshal(content, &loaded); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}
	if loaded.LoginWithTokenMap == nil {
		loaded.LoginWithTokenMap = make(map[string]string)
	}
	if loaded.HttpServicePort <= 0 || loaded.HttpServicePort > 65535 {
		loaded.HttpServicePort = DefaultHttpServicePort
	}
	// 文件里没有 UUID（随安装包分发的模板就是这样）：定下一个并写回，之后每次启动都用它
	needSave := false
	if len(loaded.GatewayUUID) < 35 {
		loaded.GatewayUUID = ConfigMode.GatewayUUID
		if len(loaded.GatewayUUID) < 35 {
			loaded.GatewayUUID = uuid.Must(uuid.NewV4()).String()
		}
		needSave = true
	}
	*ConfigMode = loaded
	if needSave {
		if err := writeLocked(ConfigMode, ConfigFilePath); err != nil {
			log.Printf("写入配置文件失败: %v", err)
		}
	}
	return nil
}

// Tokens 返回已保存的 RunId→token 的副本。
func Tokens() map[string]string {
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]string, len(ConfigMode.LoginWithTokenMap))
	for k, v := range ConfigMode.LoginWithTokenMap {
		out[k] = v
	}
	return out
}

// SetToken 记下一个服务器的登录 token 并写回配置文件。
func SetToken(runId, token string) error {
	mu.Lock()
	defer mu.Unlock()
	if ConfigMode.LoginWithTokenMap == nil {
		ConfigMode.LoginWithTokenMap = make(map[string]string)
	}
	ConfigMode.LoginWithTokenMap[runId] = token
	return writeLocked(ConfigMode, ConfigFilePath)
}

// DeleteToken 删除一个服务器的登录 token。配置里本来就没有它时不写文件，返回 false。
func DeleteToken(runId string) (bool, error) {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := ConfigMode.LoginWithTokenMap[runId]; !ok {
		return false, nil
	}
	delete(ConfigMode.LoginWithTokenMap, runId)
	return true, writeLocked(ConfigMode, ConfigFilePath)
}

// CapabilityDisabled 报告配置里是否关掉了某项能力。
func CapabilityDisabled(id string) bool {
	mu.Lock()
	defer mu.Unlock()
	if ConfigMode.Capabilities == nil {
		return false
	}
	for _, disabled := range ConfigMode.Capabilities.Disabled {
		if strings.EqualFold(strings.TrimSpace(disabled), id) {
			return true
		}
	}
	return false
}

// FilesShare 返回 files 能力的共享目录；没有配置时 root 为空。
func FilesShare() (root string, readOnly bool) {
	mu.Lock()
	defer mu.Unlock()
	if ConfigMode.Capabilities == nil || ConfigMode.Capabilities.Files == nil {
		return "", false
	}
	return strings.TrimSpace(ConfigMode.Capabilities.Files.Root), ConfigMode.Capabilities.Files.ReadOnly
}

// RequireP2PAuth 报告是否要求旧版 P2P / IPv6 直连必须携带 DirectAuth 凭证（默认 false）。
func RequireP2PAuth() bool {
	if runtimeRequireP2PAuth.Load() {
		return true
	}
	mu.Lock()
	defer mu.Unlock()
	return ConfigMode.RequireP2PAuth
}

// SetRequireP2PAuth 设置是否强制要求 P2P / IPv6 DirectAuth 校验。
func SetRequireP2PAuth(require bool) {
	mu.Lock()
	defer mu.Unlock()
	ConfigMode.RequireP2PAuth = require
}
