package tasks

import (
	"errors"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/chans"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/handle"
	utilsmodels "github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/libp2p/go-yamux"
)

const (
	// 回连访问端的 IPv6 地址多半被对方的防火墙挡着，不通是常态，不要等系统的 TCP 超时
	ipv6DialTimeout = 5 * time.Second
	// 直连进来的连接必须在这段时间内发来第一条消息
	ipv6HelloTimeout = 10 * time.Second
)

// ipv6ClientTask 接收访问端的 IPv6 监听地址，主动连过去。
// 每个地址一个协程：连不通的地址不能挡住后面的任务。
func ipv6ClientTask() {
	for task := range chans.ClientTaskChan {
		go ipv6Dial(task)
	}
}

func ipv6Dial(task models.Ipv6ClientHandleTask) {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("panic ipv6Dial: %+v", err)
		}
	}()
	if task.AuthToken == "" && config.RequireP2PAuth() {
		return
	}
	// 访问端没有公网 IPv6 时地址是空的。空地址会被当成本机，绝不能去连
	ip := net.ParseIP(task.Ipv6AddrIp)
	if ip == nil || ip.To4() != nil || task.Ipv6AddrPort <= 0 || task.Ipv6AddrPort > 65535 {
		return
	}
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(task.Ipv6AddrPort))
	conn, err := net.DialTimeout("tcp6", addr, ipv6DialTimeout)
	if err != nil {
		log.Println("ipv6 dial: " + err.Error())
		return
	}
	log.Println("ipv6 connected: " + addr)
	hello := &utilsmodels.JsonResponse{}
	if task.AuthToken != "" {
		hello = &utilsmodels.JsonResponse{
			Code:   0,
			Msg:    "DirectAuth",
			Result: task.AuthToken,
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(ipv6HelloTimeout))
	if err := msg.WriteMsg(conn, hello); err != nil {
		log.Println("ipv6 msg.WriteMsg: " + err.Error())
		conn.Close()
		return
	}
	_ = conn.SetWriteDeadline(time.Time{})
	session, err := yamux.Server(conn, yamux.DefaultConfig())
	if err != nil {
		conn.Close()
		return
	}
	handle.HandleSession(session, task.Token)
}

var (
	ipv6ListenerMu sync.Mutex
	ipv6Listener   *net.TCPListener
)

func stopIPv6Server() {
	ipv6ListenerMu.Lock()
	ln := ipv6Listener
	ipv6Listener = nil
	ipv6ListenerMu.Unlock()
	config.SetIPv6ListenPort(0)
	if ln != nil {
		_ = ln.Close()
	}
}

func ipv6ServerTask() {
	if !config.EnableIPv6Listen || !capability.Enabled(capability.IPv6) {
		return
	}
	listener, err := net.ListenTCP("tcp6", &net.TCPAddr{})
	if err != nil {
		log.Println(err)
		return
	}
	ipv6ListenerMu.Lock()
	ipv6Listener = listener
	ipv6ListenerMu.Unlock()
	listenerPort := listener.Addr().(*net.TCPAddr).Port
	log.Println("ipv6 server listening on", listenerPort)
	config.SetIPv6ListenPort(listenerPort)
	//接受验证连通性，接受连接和服务请求
	for {
		conn, err := listener.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if !capability.Enabled(capability.IPv6) {
			conn.Close()
			continue
		}
		log.Println("ipv6 server handle conn", conn.RemoteAddr().String())
		go ipv6ClientHandle(conn)
	}
}

func ipv6ClientHandle(conn net.Conn) {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("panic ipv6ClientHandle: %+v", err)
			conn.Close()
		}
	}()
	_ = conn.SetReadDeadline(time.Now().Add(ipv6HelloTimeout))
	rawMsg, err := msg.ReadMsg(conn)
	if err != nil {
		log.Println("ipv6 server 读取首条消息错误: " + err.Error())
		conn.Close()
		return
	}
	if resp, ok := rawMsg.(*utilsmodels.JsonResponse); ok && resp.Code == 0 && resp.Msg == "DirectAuth" {
		gwToken, valid := config.ConsumeIPv6Auth(resp.Result)
		if !valid {
			log.Println("ipv6 server DirectAuth 校验失败")
			conn.Close()
			return
		}
		_ = conn.SetWriteDeadline(time.Now().Add(ipv6HelloTimeout))
		if err := msg.WriteMsg(conn, &utilsmodels.JsonResponse{
			Code:   0,
			Msg:    "DirectAuthOk",
			Result: gwToken,
		}); err != nil {
			log.Println("ipv6 server 发送 DirectAuthOk 错误: " + err.Error())
			conn.Close()
			return
		}
	} else if config.RequireP2PAuth() {
		log.Println("ipv6 server 拒绝未认证直连")
		conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Server(conn, yamux.DefaultConfig())
	if err != nil {
		conn.Close()
		return
	}
	log.Println("ipv6 server handle session", conn.RemoteAddr().String())
	handle.HandleSession(session, "")
}
