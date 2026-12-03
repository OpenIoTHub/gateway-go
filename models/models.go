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
}

type LogConfig struct {
	EnableStdout bool   `yaml:"enablestdout"`
	LogFilePath  string `yaml:"logfilepath"`
}
