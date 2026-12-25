package config

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/OpenIoTHub/gateway-go/v2/models"
	uuid "github.com/satori/go.uuid"
)

const ConfigFileName = "gateway-go.yaml"

// DefaultHttpServicePort 是本地扫码页的默认端口。
const DefaultHttpServicePort = 34323

var ConfigFilePath = "./" + ConfigFileName

var GatewayLoginToken = ""

// EnableIPv6Listen 控制是否启动无前置会话的 IPv6 入站监听（默认关闭，对齐其他网关实现）。
var EnableIPv6Listen = EnvBool("GatewayEnableIPv6Listen", false)

// runtimeRequireP2PAuth 保存命令行或环境变量开启的强制 P2P/IPv6 DirectAuth 开关（不改写配置文件）。
var runtimeRequireP2PAuth atomic.Bool

const GRpcAddr = ""

// ConfigMode 是当前生效的配置。启动之后它会被 gRPC 处理、自动登录等多个协程读写，
// 这些地方一律走本包的 SetToken / DeleteToken / Tokens / Save，不要直接改 LoginWithTokenMap。
var ConfigMode = &models.GatewayConfig{
	GatewayUUID: uuid.Must(uuid.NewV4()).String(),
	LogConfig: &models.LogConfig{
		EnableStdout: true,
		LogFilePath:  "",
	},
	HttpServicePort:   DefaultHttpServicePort,
	LoginWithTokenMap: make(map[string]string),
}

// mu 保护 ConfigMode 的内容以及配置文件的写入。
var mu sync.Mutex

// ipv6ListenPort 是 IPv6 直连监听的实际端口，监听起来之后才有值。
var ipv6ListenPort atomic.Int32

func SetIPv6ListenPort(port int) { ipv6ListenPort.Store(int32(port)) }

// IPv6ListenPort 返回 IPv6 直连监听端口，尚未监听时为 0。
func IPv6ListenPort() int { return int(ipv6ListenPort.Load()) }

func init() {
	runtimeRequireP2PAuth.Store(EnvBool("GatewayRequireP2PAuth", false))
	//是否是snapcraft应用，如果是则从snapcraft指定的工作目录保存配置文件
	appDataPath, havaAppDataPath := os.LookupEnv("SNAP_USER_DATA")
	if havaAppDataPath {
		ConfigFilePath = filepath.Join(appDataPath, ConfigFileName)
	}
}

// SetRuntimeRequireP2PAuth 设置运行期强制 P2P/IPv6 DirectAuth 标志（不落盘）。
func SetRuntimeRequireP2PAuth(require bool) {
	runtimeRequireP2PAuth.Store(require)
}
