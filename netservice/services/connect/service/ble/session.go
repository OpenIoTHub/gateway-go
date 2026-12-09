package ble

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

const (
	// controlLimit 是等着写进流的应答、notify、disconnected 的字节数上限。它们不能丢，
	// 访问端一直不读、积到这么多时只好关流。
	controlLimit = 4 << 20
	// advLimit 是等着写进流的 adv 的字节数上限：流写不动时丢掉最早的 adv。
	advLimit = 256 << 10
	// opQueue 是一条连接上排队的指令数上限，满了回 busy。
	opQueue = 64
	// opTimeout：一次服务发现、读、写或订阅最长等这么久。
	opTimeout = 30 * time.Second
	// connect 的 timeout（毫秒）：缺省值与上限（§6.6）。
	defaultConnectTimeout = 10000
	maxConnectTimeout     = 30000
)

// serve 处理一条 ble 流：控制器可用时应答 Success，之后两个方向上都是一连串的帧，直到任意一方关流。
// 关流时停止这条流的扫描、断开这条流建立的全部连接。
func serve(stream net.Conn, backend Backend) error {
	defer stream.Close()
	if err := backend.Ready(); err != nil {
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: err.Error()})
		return err
	}
	if err := msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: "{}"}); err != nil {
		return err
	}
	return newSession(stream, backend).run()
}

// session 是一条 ble 流。
type session struct {
	stream  net.Conn
	backend Backend
	out     *outbox
	// ctx 在流关闭时取消：正在进行的连接和 GATT 操作随之放弃
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	scanning bool
	conns    map[int]*connection
	nextConn int
	// peers 是这条流连着或正在连的地址
	peers map[string]bool
}

func newSession(stream net.Conn, backend Backend) *session {
	ctx, cancel := context.WithCancel(context.Background())
	return &session{
		stream:  stream,
		backend: backend,
		out:     newOutbox(),
		ctx:     ctx,
		cancel:  cancel,
		conns:   map[int]*connection{},
		peers:   map[string]bool{},
	}
}

func (s *session) run() error {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.out.writeTo(s.stream); err != nil {
			s.stream.Close()
		}
	}()
	defer s.shutdown()
	for {
		body, err := readFrame(s.stream)
		if err != nil {
			if errors.Is(err, errFrameSize) {
				log.Println("ble: " + err.Error())
				return err
			}
			// 访问端关流
			return nil
		}
		c, err := parseCommand(body)
		if err != nil {
			log.Println("ble: " + err.Error())
			return err
		}
		s.dispatch(c)
	}
}

func (s *session) shutdown() {
	s.mu.Lock()
	s.closed = true
	scanning := s.scanning
	links := make([]Link, 0, len(s.conns))
	for _, c := range s.conns {
		links = append(links, c.link)
		c.stopLocked()
	}
	s.mu.Unlock()
	s.cancel()
	if scanning {
		s.backend.StopScan(s)
	}
	for _, l := range links {
		l.Close()
	}
	s.out.close()
	s.stream.Close()
	s.wg.Wait()
}

func (s *session) dispatch(c *command) {
	if c.id == nil {
		s.fail(nil, Errorf(CodeBadRequest, "missing or non-integer id"))
		return
	}
	switch c.op {
	case "scan":
		s.scan(c)
	case "stopScan":
		s.backend.StopScan(s)
		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
		s.ok(c.id, nil)
	case "connect":
		s.connect(c)
	case "disconnect", "services", "read", "write", "subscribe":
		s.onConnection(c)
	default:
		s.fail(c.id, Errorf(CodeBadRequest, "unknown op %q", c.op))
	}
}

// scan 开始扫描。active 是最低要求：只能主动扫描的后端对 active:false 的流也主动扫描。
func (s *session) scan(c *command) {
	if err := s.backend.StartScan(s, c.boolean("active", false)); err != nil {
		s.fail(c.id, asError(err))
		return
	}
	s.mu.Lock()
	s.scanning = true
	s.mu.Unlock()
	s.ok(c.id, nil)
}

// Advertisement 把一次广播交给访问端（Scanner）。流写不动时它是唯一可以丢的。
func (s *session) Advertisement(adv *Advertisement) {
	ev := advEvent{
		Event:       "adv",
		Address:     adv.Address,
		AddressType: adv.AddressType,
		RSSI:        adv.RSSI,
		Data:        hex.EncodeToString(adv.Data),
		Connectable: adv.Connectable,
	}
	if adv.ScanResponse != nil {
		sr := hex.EncodeToString(adv.ScanResponse)
		ev.ScanResponse = &sr
	}
	frame, err := encodeFrame(ev)
	if err != nil {
		return
	}
	s.out.pushAdv(frame)
}

func (s *session) connect(c *command) {
	address, e := c.address()
	if e != nil {
		s.fail(c.id, e)
		return
	}
	addressType, e := c.addressType()
	if e != nil {
		s.fail(c.id, e)
		return
	}
	timeout, ok := c.integer("timeout")
	if !ok || timeout <= 0 {
		timeout = defaultConnectTimeout
	}
	if timeout > maxConnectTimeout {
		timeout = maxConnectTimeout
	}
	s.startConnect(c.id, address, addressType, time.Duration(timeout)*time.Millisecond)
}

// startConnect 在自己的协程里建立连接：连接最长要等 30 秒，其间这条流上的别的指令照常处理。
// 这条流已经连着（或正在连）同一地址时回 busy；别的流连着同一地址时由后端共用底层连接。
func (s *session) startConnect(id json.RawMessage, address, addressType string, timeout time.Duration) {
	s.mu.Lock()
	if s.peers[address] {
		s.mu.Unlock()
		s.fail(id, Errorf(CodeBusy, "this stream is already connected to %s", address))
		return
	}
	s.peers[address] = true
	s.nextConn++
	conn := &connection{id: s.nextConn, s: s, address: address}
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		link, err := s.backend.Connect(ctx, address, addressType, conn)
		timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			s.mu.Lock()
			delete(s.peers, address)
			s.mu.Unlock()
			if timedOut {
				s.fail(id, Errorf(CodeTimeout, "no connection to %s within %v", address, timeout))
			} else {
				s.fail(id, asError(err))
			}
			return
		}
		s.mu.Lock()
		if s.closed || conn.lost {
			closed := s.closed
			delete(s.peers, address)
			s.mu.Unlock()
			link.Close()
			if !closed {
				s.fail(id, Errorf(CodeFailed, "%s disconnected while connecting", address))
			}
			return
		}
		conn.link = link
		conn.ops = make(chan func(), opQueue)
		s.conns[conn.id] = conn
		s.wg.Add(1)
		go conn.work()
		// 在锁里应答：之后这条连接的 disconnected 一定排在应答后面
		s.ok(id, map[string]interface{}{"conn": conn.id, "mtu": link.MTU()})
		s.mu.Unlock()
	}()
}

// onConnection 把一条连接上的指令排进这条连接的队列：同一条连接上的读写按到达的顺序执行。
func (s *session) onConnection(c *command) {
	connID, e := c.conn()
	if e != nil {
		s.fail(c.id, e)
		return
	}
	run, e := s.prepare(c)
	if e != nil {
		s.fail(c.id, e)
		return
	}
	s.mu.Lock()
	conn := s.conns[connID]
	if conn == nil || conn.stopped {
		s.mu.Unlock()
		s.fail(c.id, Errorf(CodeNotConnected, "no connection %d on this stream", connID))
		return
	}
	id := c.id
	op := func() {
		s.mu.Lock()
		stopped := conn.stopped
		s.mu.Unlock()
		if stopped {
			s.fail(id, Errorf(CodeNotConnected, "connection %d is closed", conn.id))
			return
		}
		run(conn)
	}
	select {
	case conn.ops <- op:
		s.mu.Unlock()
	default:
		s.mu.Unlock()
		s.fail(c.id, Errorf(CodeBusy, "too many pending operations on connection %d", connID))
	}
}

// prepare 检查一条连接指令的字段，返回执行它的函数。字段有误时立刻回 bad_request，不排队。
func (s *session) prepare(c *command) (func(*connection), *Error) {
	id := c.id
	withTimeout := func(f func(ctx context.Context, link Link)) func(*connection) {
		return func(conn *connection) {
			ctx, cancel := context.WithTimeout(s.ctx, opTimeout)
			defer cancel()
			f(ctx, conn.link)
		}
	}
	switch c.op {
	case "disconnect":
		return func(conn *connection) {
			conn.link.Close()
			s.mu.Lock()
			conn.stopLocked()
			s.mu.Unlock()
			s.ok(id, nil)
		}, nil
	case "services":
		return withTimeout(func(ctx context.Context, link Link) {
			services, err := link.Services(ctx)
			if err != nil {
				s.fail(id, asError(err))
				return
			}
			if services == nil {
				services = []Service{}
			}
			s.ok(id, map[string]interface{}{"services": services})
		}), nil
	case "read":
		handle, e := c.handle()
		if e != nil {
			return nil, e
		}
		return withTimeout(func(ctx context.Context, link Link) {
			value, err := link.Read(ctx, handle)
			if err != nil {
				s.fail(id, asError(err))
				return
			}
			s.ok(id, map[string]interface{}{"value": hex.EncodeToString(value)})
		}), nil
	case "write":
		handle, e := c.handle()
		if e != nil {
			return nil, e
		}
		value, e := c.bytes("value")
		if e != nil {
			return nil, e
		}
		if len(value) > maxValue {
			return nil, Errorf(CodeBadRequest, "value is %d bytes; an attribute value is at most %d", len(value), maxValue)
		}
		response := c.boolean("response", true)
		return withTimeout(func(ctx context.Context, link Link) {
			// 不要应答的写只有一个报文：放不进 MTU 的写不出去
			if mtu := link.MTU(); !response && len(value) > mtu-3 {
				s.fail(id, Errorf(CodeBadRequest, "a write without response carries at most %d bytes (mtu %d)", mtu-3, mtu))
				return
			}
			if err := link.Write(ctx, handle, value, response); err != nil {
				s.fail(id, asError(err))
				return
			}
			s.ok(id, nil)
		}), nil
	case "subscribe":
		handle, e := c.handle()
		if e != nil {
			return nil, e
		}
		enable, e := c.requiredBool("enable")
		if e != nil {
			return nil, e
		}
		indicate := c.boolean("indicate", false)
		return withTimeout(func(ctx context.Context, link Link) {
			if err := link.Subscribe(ctx, handle, enable, indicate); err != nil {
				s.fail(id, asError(err))
				return
			}
			s.ok(id, nil)
		}), nil
	}
	return nil, Errorf(CodeBadRequest, "unknown op %q", c.op)
}

// ok 发出成功应答 {"id":n,"ok":true,…}。
func (s *session) ok(id json.RawMessage, fields map[string]interface{}) {
	m := map[string]interface{}{"ok": true}
	for k, v := range fields {
		m[k] = v
	}
	if id != nil {
		m["id"] = id
	}
	frame, err := encodeFrame(m)
	if err != nil {
		s.fail(id, Errorf(CodeFailed, "%s", err.Error()))
		return
	}
	s.sendFrame(frame)
}

// fail 发出失败应答 {"id":n,"ok":false,"error":"…","message":"…"}，gatt 错误另带 att。
func (s *session) fail(id json.RawMessage, e *Error) {
	m := map[string]interface{}{"ok": false, "error": e.Code, "message": e.Message}
	if e.Code == CodeGATT {
		m["att"] = e.ATT
	}
	if id != nil {
		m["id"] = id
	}
	frame, err := encodeFrame(m)
	if err != nil {
		return
	}
	s.sendFrame(frame)
}

// send 发出一个事件（notify、disconnected）。
func (s *session) send(v interface{}) {
	frame, err := encodeFrame(v)
	if err != nil {
		log.Println("ble: cannot encode an event:", err)
		return
	}
	s.sendFrame(frame)
}

// sendFrame 把应答或事件放进发送队列。它们不能丢：队列积满说明访问端不读了，关流。
func (s *session) sendFrame(frame []byte) {
	if !s.out.pushControl(frame) {
		log.Println("ble: the access client stopped reading; closing the stream")
		s.stream.Close()
	}
}

// connection 是一条流上的一条 GATT 连接。它的字段由 session.mu 保护。
type connection struct {
	id      int
	s       *session
	address string
	link    Link
	// ops 是这条连接上排队的指令，连接建立之后才有
	ops chan func()
	// lost：对端或控制器已经断开了它（可能发生在连接还没建立完的时候）
	lost bool
	// stopped：不再受理指令（已断开、访问端 disconnect 了、或者流关了）
	stopped bool
}

func (c *connection) work() {
	defer c.s.wg.Done()
	for op := range c.ops {
		op()
	}
}

// stopLocked 让这条连接不再受理指令；调用时持有 session.mu。
func (c *connection) stopLocked() {
	if c.stopped || c.ops == nil {
		c.stopped = true
		return
	}
	c.stopped = true
	delete(c.s.conns, c.id)
	delete(c.s.peers, c.address)
	close(c.ops)
}

// Notification 实现 LinkEvents。
func (c *connection) Notification(handle uint16, value []byte) {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || c.stopped || c.ops == nil {
		return
	}
	s.send(notifyEvent{Event: "notify", Conn: c.id, Handle: handle, Value: hex.EncodeToString(value)})
}

// Disconnected 实现 LinkEvents。
func (c *connection) Disconnected(reason int) {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.lost {
		return
	}
	c.lost = true
	if s.closed || c.stopped || c.ops == nil {
		// 还在连接中：由 startConnect 回失败；已经 disconnect 或关流：不再报告
		return
	}
	c.stopLocked()
	s.send(disconnectedEvent{Event: "disconnected", Conn: c.id, Reason: reason})
}

type advEvent struct {
	Event        string  `json:"event"`
	Address      string  `json:"address"`
	AddressType  string  `json:"addressType,omitempty"`
	RSSI         int     `json:"rssi"`
	Data         string  `json:"data"`
	ScanResponse *string `json:"scanResponse,omitempty"`
	Connectable  bool    `json:"connectable"`
}

type notifyEvent struct {
	Event  string `json:"event"`
	Conn   int    `json:"conn"`
	Handle uint16 `json:"handle"`
	Value  string `json:"value"`
}

type disconnectedEvent struct {
	Event  string `json:"event"`
	Conn   int    `json:"conn"`
	Reason int    `json:"reason"`
}

// outbox 是等着写进流的帧：应答与事件按顺序全部写出，adv 在积压时丢掉最早的。
type outbox struct {
	mu          sync.Mutex
	ready       *sync.Cond
	control     [][]byte
	controlSize int
	adv         [][]byte
	advSize     int
	closed      bool
}

func newOutbox() *outbox {
	o := &outbox{}
	o.ready = sync.NewCond(&o.mu)
	return o
}

// pushControl 放进一条不能丢的帧；积压超过 controlLimit 时返回 false。
func (o *outbox) pushControl(frame []byte) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return true
	}
	if o.controlSize+len(frame) > controlLimit {
		return false
	}
	o.control = append(o.control, frame)
	o.controlSize += len(frame)
	o.ready.Signal()
	return true
}

// pushAdv 放进一条 adv；积压超过 advLimit 时丢掉最早的 adv。
func (o *outbox) pushAdv(frame []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	o.adv = append(o.adv, frame)
	o.advSize += len(frame)
	for o.advSize > advLimit && len(o.adv) > 1 {
		o.advSize -= len(o.adv[0])
		o.adv[0] = nil
		o.adv = o.adv[1:]
	}
	o.ready.Signal()
}

// pop 取出下一帧（应答与事件优先）；队列空时等着，关闭后返回 false。
func (o *outbox) pop() ([]byte, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for len(o.control) == 0 && len(o.adv) == 0 && !o.closed {
		o.ready.Wait()
	}
	if o.closed {
		return nil, false
	}
	if len(o.control) > 0 {
		frame := o.control[0]
		o.control[0] = nil
		o.control = o.control[1:]
		o.controlSize -= len(frame)
		return frame, true
	}
	frame := o.adv[0]
	o.adv[0] = nil
	o.adv = o.adv[1:]
	o.advSize -= len(frame)
	return frame, true
}

// writeTo 把帧依次写进 w，直到队列关闭（返回 nil）或写失败。
func (o *outbox) writeTo(w io.Writer) error {
	for {
		frame, ok := o.pop()
		if !ok {
			return nil
		}
		if _, err := w.Write(frame); err != nil {
			return err
		}
	}
}

func (o *outbox) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	o.control = nil
	o.adv = nil
	o.ready.Broadcast()
}
