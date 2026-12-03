//go:build ios

package service

// iOS 上取不到主机信息（gopsutil 不支持）。
func fillHostInfo(gi *GatewayInfo) {}
