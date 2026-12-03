package conn

import "time"

// dialTimeout 是网关连接内网目标的最长等待时间。
// 不设的话，连到被防火墙丢包的目标会一直占着流和协程，直到系统的 TCP 超时（一两分钟甚至更久）。
const dialTimeout = 30 * time.Second
