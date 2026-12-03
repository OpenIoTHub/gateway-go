// Package accesslog 记下访问端最近让网关做了什么（类型与目标），供网关自己的页面展示。
//
// 日志只在内存里保留固定条数（Capacity），每条的字符串有长度上限，所以占用的内存有确定的上界
// （约 Capacity × (MaxTarget + MaxError) 字节）；不落盘，重启后清空。约定见 PROTOCOL §12.1。
package accesslog

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// Capacity 是最多保留的条数，满了以后覆盖最旧的。
	Capacity = 200
	// MaxTarget、MaxError 是 target / error 的最大字节数，超出的部分截掉。
	MaxTarget = 256
	MaxError  = 128
)

// 请求类型。
const (
	TypeTCP     = "tcp"
	TypeSTCP    = "stcp"
	TypeUDP     = "udp"
	TypeSSH     = "ssh"
	TypeWs      = "ws"
	TypeWss     = "wss"
	TypeSerial  = "serial"
	TypeService = "service"
	TypeCheck   = "check"
)

// Disabled 是被裁剪 / 关闭的能力的请求记下的原因。
const Disabled = "disabled"

// Entry 是一条访问记录。
type Entry struct {
	// Time 是这条记录最近一次发生的时间（Unix 秒）。
	Time   int64  `json:"time"`
	Type   string `json:"type"`
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	// Error 在失败时是一句原因，成功时为空。
	Error string `json:"error"`
	// Count 是连续发生的次数：与上一条的类型、目标、结果都相同的请求不新增记录。
	Count int `json:"count"`
}

// Log 是一个固定容量的环形缓冲区，可以并发使用。
type Log struct {
	mu      sync.Mutex
	entries []Entry // 长度不超过 capacity；写满后按 next 循环覆盖
	next    int     // 下一条写入的位置（写满之后有意义）
	cap     int
	now     func() time.Time
}

// New 创建一个最多保留 capacity 条的日志；capacity 不大于 0 时什么都不记。
func New(capacity int) *Log {
	if capacity < 0 {
		capacity = 0
	}
	return &Log{cap: capacity, now: time.Now}
}

// Default 是网关进程里唯一的访问日志。
var Default = New(Capacity)

// Capacity 返回最多保留的条数。
func (l *Log) Capacity() int { return l.cap }

// Record 记一条。errText 为空表示成功。
func (l *Log) Record(typ, target, errText string) {
	if l.cap == 0 {
		return
	}
	target = truncate(target, MaxTarget)
	errText = truncate(errText, MaxError)
	ok := errText == ""
	now := l.now().Unix()

	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.entries); n > 0 {
		last := &l.entries[(l.next+n-1)%n]
		if n < l.cap {
			last = &l.entries[n-1]
		}
		if last.Type == typ && last.Target == target && last.OK == ok {
			last.Count++
			last.Time = now
			last.Error = errText
			return
		}
	}
	e := Entry{Time: now, Type: typ, Target: target, OK: ok, Error: errText, Count: 1}
	if len(l.entries) < l.cap {
		l.entries = append(l.entries, e)
		return
	}
	l.entries[l.next] = e
	l.next = (l.next + 1) % l.cap
}

// Snapshot 返回最近的记录，从新到旧；limit 不大于 0 时返回全部。
func (l *Log) Snapshot(limit int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.entries)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Entry, 0, limit)
	newest := n - 1
	if n == l.cap && n > 0 {
		newest = (l.next + n - 1) % n
	}
	for i := 0; i < limit; i++ {
		out = append(out, l.entries[(newest-i+n)%n])
	}
	return out
}

// truncate 把 s 截到最多 max 字节，不切断 UTF-8 字符。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// HostPort 写成 host:port，IPv6 字面量加方括号。
func HostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// URL 去掉 URL 里可能带凭据的部分：userinfo、查询串和片段。
func URL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		// 解析不了的也不能原样记下：只留问号、井号之前且不含 userinfo 的部分
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		if i := strings.LastIndex(raw, "@"); i >= 0 {
			if j := strings.Index(raw, "://"); j >= 0 && j < i {
				raw = raw[:j+3] + raw[i+1:]
			} else {
				raw = raw[i+1:]
			}
		}
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
