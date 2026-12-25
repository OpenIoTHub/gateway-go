package config

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strings"
)

// EnvBool 解析布尔环境变量：非空且不为 "0" / "false" / "off" / "no" 时返回 true；未设置时返回 defaultVal。
func EnvBool(key string, defaultVal bool) bool {
	val, ok := os.LookupEnv(key)
	if !ok {
		return defaultVal
	}
	v := strings.TrimSpace(strings.ToLower(val))
	if v == "" {
		return defaultVal
	}
	switch v {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// TLSClientConfig 返回信任系统根证书并附加 SSL_CERT_FILE（若已设置）的客户端 TLS 配置。
// macOS 与 Windows 上 Go 标准库默认走系统证书库而忽略 SSL_CERT_FILE，显式加载使各平台行为一致。
func TLSClientConfig() *tls.Config {
	certFile := strings.TrimSpace(os.Getenv("SSL_CERT_FILE"))
	if certFile == "" {
		return nil
	}
	pemData, err := os.ReadFile(certFile)
	if err != nil {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemData) {
		return nil
	}
	return &tls.Config{RootCAs: pool}
}
