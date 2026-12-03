//go:build !ios

package service

import "github.com/shirou/gopsutil/v3/host"

// fillHostInfo 补上主机一侧的信息；取不到的项留空。
func fillHostInfo(gi *GatewayInfo) {
	hostInfo, _ := host.Info()
	if hostInfo == nil {
		return
	}
	if gi.Hostname == "" {
		gi.Hostname = hostInfo.Hostname
	}
	gi.Platform = hostInfo.Platform
	gi.PlatformVersion = hostInfo.PlatformVersion
	gi.KernelVersion = hostInfo.KernelVersion
	gi.BootTime = int64(hostInfo.BootTime)
	gi.SystemUptime = int64(hostInfo.Uptime)
}
