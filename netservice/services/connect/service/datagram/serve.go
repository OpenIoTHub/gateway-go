package datagram

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"golang.org/x/net/ipv4"
)

const (
	// receiveBuffer 比任何 UDP 报文都大：读到的总是完整的报文，不会转发被截断的内容。
	receiveBuffer = 64 << 10
	// queueLimit 是等着写进流的帧的字节数上限：流写不动的时候丢弃新收到的报文，不无限缓冲。
	queueLimit = 256 << 10
	// learnedZoneLimit 是"链路本地地址 → 网卡"的记录条数上限。
	learnedZoneLimit = 1024
	// interfacesMaxAge：网卡会变（Wi-Fi 重连、插拔网线），隔这么久重新读一次。
	interfacesMaxAge = 30 * time.Second
	// MulticastTTL：组播探测只发到本网段附近（§6.4 要求 1 到 4）。
	MulticastTTL = 1
)

// Serve 处理一条 datagram 流：应答 Success 之后，流在两个方向上都是一连串的帧，
// 直到任意一方关流。每个地址族一个 UDP 套接字，绑定通配地址和 Config 里的端口（没有给就由系统分配），
// 与这条流同生共死。
func Serve(stream net.Conn, service *models.NewService) error {
	defer stream.Close()
	port, err := bindPort(service.Config)
	if err != nil {
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: err.Error()})
		return err
	}
	v4, err4 := listenV4(port)
	if port != 0 && v4 == nil {
		// 指定了端口却绑不上：设备的应答收不到，这条流没有用
		reason := fmt.Errorf("cannot bind UDP port %d: %w", port, err4)
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: reason.Error()})
		return reason
	}
	// "udp6" 的套接字设了 IPV6_V6ONLY（net 包对 "udp6" 总是这样做）：只收发 IPv6，
	// 和 IPv4 的同一端口不冲突，来源不会是映射地址。这个端口在 IPv6 上绑不上时只是 IPv6 不可用。
	// 两个套接字都不设 SO_REUSEADDR / SO_REUSEPORT（net 包只给组播地址设）：端口被占用就是绑不上。
	v6, err6 := net.ListenUDP("udp6", &net.UDPAddr{Port: port})
	if v4 == nil && v6 == nil {
		reason := errors.Join(err4, err6)
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "cannot open a UDP socket: " + reason.Error()})
		return reason
	}
	c := &channel{stream: stream, v4: v4, v6: v6, queue: newSendQueue(), zones: map[netip.Addr]string{}}
	result := "{}"
	if v4 != nil {
		result = fmt.Sprintf(`{"port":%d}`, v4.LocalAddr().(*net.UDPAddr).Port)
	}
	if err := msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: result}); err != nil {
		c.close()
		return err
	}

	var wg sync.WaitGroup
	// 退出时先把套接字、队列和流都关掉，下面的协程才会结束
	defer func() {
		c.close()
		wg.Wait()
	}()
	for _, conn := range []*net.UDPConn{v4, v6} {
		if conn == nil {
			continue
		}
		wg.Add(1)
		go func(conn *net.UDPConn) {
			defer wg.Done()
			c.receive(conn)
		}(conn)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.write()
	}()

	buf := make([]byte, maxBody)
	for {
		addr, payload, known, err := readFrame(stream, buf)
		if err != nil {
			if errors.Is(err, errShortFrame) {
				log.Println("datagram: " + err.Error())
				return err
			}
			// 访问端关流
			return nil
		}
		if known {
			c.send(addr, payload)
		}
	}
}

// bindPort 取出 Config 里要绑定的本地端口（能力参数 bind）。Config 为空、不是 JSON 对象、
// 或者没有 port 时返回 0，即由系统分配；port 不是 1–65535 的整数时返回错误。
func bindPort(config string) (int, error) {
	if strings.TrimSpace(config) == "" {
		return 0, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(config), &fields) != nil {
		return 0, nil
	}
	raw, ok := fields["port"]
	if !ok {
		return 0, nil
	}
	// 字符串、布尔、对象解不进 float64；null 解完是 0
	var port float64
	if json.Unmarshal(raw, &port) != nil || port != math.Trunc(port) || port < 1 || port > 65535 {
		return 0, errors.New("port must be an integer from 1 to 65535")
	}
	return int(port), nil
}

// listenV4 绑定 IPv4 通配地址和 port（0 表示由系统分配）。套接字能发往广播和组播地址
// （能力参数 broadcast、multicast）；选项设不上时照常作为单播套接字使用。
func listenV4(port int) (*net.UDPConn, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return nil, err
	}
	if BroadcastSupported {
		if raw, err := conn.SyscallConn(); err == nil {
			var serr error
			if err := raw.Control(func(fd uintptr) { serr = setBroadcast(fd) }); err != nil || serr != nil {
				log.Println("datagram: cannot enable broadcast:", errors.Join(err, serr))
			}
		}
	}
	if err := ipv4.NewPacketConn(conn).SetMulticastTTL(MulticastTTL); err != nil {
		log.Println("datagram: cannot set the multicast TTL:", err)
	}
	return conn, nil
}

// channel 是一条 datagram 流和它的套接字。
type channel struct {
	stream net.Conn
	v4, v6 *net.UDPConn
	queue  *sendQueue

	closeOnce sync.Once

	mu sync.Mutex
	// zones：链路本地地址（不带区域）→ 上次收到它的报文时的网卡
	zones map[netip.Addr]string
	// interfaces：有链路本地地址的网卡名
	interfaces   []string
	interfacesAt time.Time
}

func (c *channel) close() {
	c.closeOnce.Do(func() {
		if c.v4 != nil {
			c.v4.Close()
		}
		if c.v6 != nil {
			c.v6.Close()
		}
		c.queue.close()
		c.stream.Close()
	})
}

// receive 把套接字收到的报文编成帧放进发送队列，直到套接字关闭。
func (c *channel) receive(conn *net.UDPConn) {
	buf := make([]byte, receiveBuffer)
	for {
		n, src, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// 上一次发送引起的 ICMP 错误等：与这个报文无关，继续收（稍等一下，错误持续时不空转）
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if n > MaxPayload {
			continue
		}
		ip := src.Addr().Unmap()
		if zone := ip.Zone(); zone != "" {
			ip = ip.WithZone("")
			c.learn(ip, zone)
		}
		c.queue.push(encodeFrame(netip.AddrPortFrom(ip, src.Port()), buf[:n]))
	}
}

// write 把队列里的帧写进流，直到队列关闭或流写失败。
func (c *channel) write() {
	for {
		frame, ok := c.queue.pop()
		if !ok {
			return
		}
		if _, err := c.stream.Write(frame); err != nil {
			c.close()
			return
		}
	}
}

func (c *channel) learn(ip netip.Addr, zone string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.zones) >= learnedZoneLimit {
		c.zones = map[netip.Addr]string{}
	}
	c.zones[ip] = zone
}

// send 把 payload 作为一个 UDP 报文发往 to。UDP 的语义原样保留：发不出去（没有路由、目标不可达、
// 这个地址族的套接字没开出来）就丢，不报告，套接字照常可用。
func (c *channel) send(to netip.AddrPort, payload []byte) {
	ip := to.Addr()
	if ip.Is4() {
		if c.v4 != nil {
			_, _ = c.v4.WriteToUDPAddrPort(payload, to)
		}
		return
	}
	if c.v6 == nil {
		return
	}
	if !ip.IsLinkLocalUnicast() {
		_, _ = c.v6.WriteToUDPAddrPort(payload, to)
		return
	}
	// 链路本地地址在帧里不带区域：收到过它的报文就用那一次的网卡，
	// 否则在每一块有链路本地地址的网卡上各发一份（对端只会在其中一块上）
	for _, zone := range c.zonesFor(ip) {
		_, _ = c.v6.WriteToUDPAddrPort(payload, netip.AddrPortFrom(ip.WithZone(zone), to.Port()))
	}
}

func (c *channel) zonesFor(ip netip.Addr) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if zone, ok := c.zones[ip]; ok {
		return []string{zone}
	}
	if c.interfaces == nil || time.Since(c.interfacesAt) > interfacesMaxAge {
		c.interfaces = linkLocalInterfaces()
		c.interfacesAt = time.Now()
	}
	return c.interfaces
}

// linkLocalInterfaces 列出本机有 IPv6 链路本地地址的网卡（已启用，不含回环）。
func linkLocalInterfaces() []string {
	names := []string{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return names
	}
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if ok && ipNet.IP.To4() == nil && ipNet.IP.IsLinkLocalUnicast() {
				names = append(names, ifi.Name)
				break
			}
		}
	}
	return names
}

// sendQueue 是等着写进流的帧：按字节数封顶，满了就丢新来的。
type sendQueue struct {
	mu     sync.Mutex
	ready  *sync.Cond
	frames [][]byte
	size   int
	closed bool
}

func newSendQueue() *sendQueue {
	q := &sendQueue{}
	q.ready = sync.NewCond(&q.mu)
	return q
}

func (q *sendQueue) push(frame []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.size+len(frame) > queueLimit {
		return
	}
	q.frames = append(q.frames, frame)
	q.size += len(frame)
	q.ready.Signal()
}

// pop 取出最早的一帧；队列空的时候等着，队列关闭后返回 false。
func (q *sendQueue) pop() ([]byte, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.frames) == 0 && !q.closed {
		q.ready.Wait()
	}
	if q.closed {
		return nil, false
	}
	frame := q.frames[0]
	q.frames[0] = nil
	q.frames = q.frames[1:]
	q.size -= len(frame)
	return frame, true
}

func (q *sendQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.frames = nil
	q.ready.Broadcast()
}
