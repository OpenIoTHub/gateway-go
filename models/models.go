package models

// GatewayConfig 是网关的配置文件。
//
// yaml 键名是已发布的配置文件格式（Homebrew、OpenWrt、deb/rpm 安装后留在用户机器上的文件都用它），
// 升级后必须能原样读回，所以这里把键名显式写死，不能改。
type GatewayConfig struct {
	GatewayUUID       string            `yaml:"gatewayuuid" json:"uuid"`
	LogConfig         *LogConfig        `yaml:"logconfig" json:"log"`
	HttpServicePort   int               `yaml:"http_service_port" json:"http_service_port"`
	LoginWithTokenMap map[string]string `yaml:"loginwithtokenmap" json:"tokens"`
	// Capabilities 是可选项：没有配置时不写进文件，旧版本读到它也会忽略。
	Capabilities *CapabilitiesConfig `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
	// RequireP2PAuth 为 true 时强制要求旧版 P2P 与 IPv6 直连携带 DirectAuth 凭证（默认 false 兼容旧访问端）。
	RequireP2PAuth bool `yaml:"require_p2p_auth,omitempty" json:"require_p2p_auth,omitempty"`
}

// CapabilitiesConfig 按使用场景增减网关的非核心能力。
type CapabilitiesConfig struct {
	// Disabled 列出不提供的能力 id（见 capability 包），例如 ssh、tap、desktop。
	Disabled []string `yaml:"disabled,omitempty" json:"disabled,omitempty"`
	// Files 配置了共享目录才提供 files 能力。
	Files *FilesConfig `yaml:"files,omitempty" json:"files,omitempty"`
}

// FilesConfig 是 files 能力共享给访问端的目录。
type FilesConfig struct {
	Root     string `yaml:"root" json:"root"`
	ReadOnly bool   `yaml:"readonly" json:"readonly"`
}

type LogConfig struct {
	EnableStdout bool   `yaml:"enablestdout"`
	LogFilePath  string `yaml:"logfilepath"`
}
