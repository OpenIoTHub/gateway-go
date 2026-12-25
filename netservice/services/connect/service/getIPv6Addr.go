package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/chans"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	models2 "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/getip/v2/iputils"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// GetIPv6Addr 传过来一个ipv6Addr+port返回一个ipv6Addr+port，传过来的ipv6Addr+port用于这边通过channel通知连接，
// 访问端获取的ipv6Addr+port用于先校验连通性再有连接需求的时候使用连接
func GetIPv6Addr(stream net.Conn, service *models.NewService) error {
	return GetIPv6AddrWithToken(stream, service, "")
}

// GetIPv6AddrWithToken 处理 GetIPv6Addr 并把当前会话的 token 传给回连任务，以便删除服务器时一并断开回连会话。
func GetIPv6AddrWithToken(stream net.Conn, service *models.NewService, tokenStr string) error {
	defer stream.Close()
	//从service读取访问者监听ipv6端口号，这里将ipv6地址+port通过chan发送到任务创建连接并处理请求
	var remoteIpv6ServerConfig models2.Ipv6ClientHandleTask
	err := json.Unmarshal([]byte(service.Config), &remoteIpv6ServerConfig)
	if err != nil {
		log.Println("json.Unmarshal([]byte(service.Config), &config):" + err.Error())
		// 直接关流时访问端读应答得到 unexpected EOF（need 4 bytes, got 0）。
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "invalid GetIPv6Addr config"})
		return err
	}
	if remoteIpv6ServerConfig.AuthToken == "" && config.RequireP2PAuth() {
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "p2p auth required"})
		return errors.New("p2p auth required")
	}
	remoteIpv6ServerConfig.Token = tokenStr

	gwToken := ""
	if remoteIpv6ServerConfig.AuthToken != "" {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "generate auth token failed"})
			return err
		}
		gwToken = hex.EncodeToString(raw[:])
		config.RegisterIPv6Auth(remoteIpv6ServerConfig.AuthToken, gwToken)
	}

	// 回连只是锦上添花，任务队列满了就放弃这一次，不能让应答卡在这里
	select {
	case chans.ClientTaskChan <- remoteIpv6ServerConfig:
	default:
		log.Println("IPv6 回连任务过多，忽略本次请求")
	}
	//访问者只要保存提供服务的ipv6地址+端口，有连接请求时创建连接
	ipv6Info := models2.Ipv6ClientHandleTask{
		// 公网ipv6地址，可能为空字符串代表没有或者没获取到
		Ipv6AddrIp:   publicIPv6(),
		Ipv6AddrPort: config.IPv6ListenPort(),
		AuthToken:    gwToken,
	}
	rstByte, err := json.Marshal(ipv6Info)
	if err != nil {
		log.Println("json.Marshal(ipv6Info)：" + err.Error())
		return err
	}
	err = msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(rstByte)})
	if err != nil {
		log.Println("写消息错误：" + err.Error())
	}
	return err
}

const (
	// 公网地址很少变，而查询要访问外网的地址回显服务；每个访问端会话建立时都会来问一次
	publicIPv6TTL     = time.Minute
	publicIPv6Timeout = 10 * time.Second
)

var publicIPv6Cache struct {
	mu      sync.Mutex
	addr    string
	fetched time.Time
}

// publicIPv6 返回本机的公网 IPv6 地址，没有或查不到时为空串。
func publicIPv6() string {
	if override, ok := os.LookupEnv("OIH_PUBLIC_IPV6"); ok {
		return strings.TrimSpace(override)
	}
	publicIPv6Cache.mu.Lock()
	defer publicIPv6Cache.mu.Unlock()
	if !publicIPv6Cache.fetched.IsZero() && time.Since(publicIPv6Cache.fetched) < publicIPv6TTL {
		return publicIPv6Cache.addr
	}
	// iputils 的查询没有超时，这里限时等待；超时的那次查询在后台自行结束
	result := make(chan string, 1)
	go func() { result <- iputils.GetMyPublicIpv6() }()
	addr := ""
	select {
	case addr = <-result:
	case <-time.After(publicIPv6Timeout):
		log.Println("查询公网 IPv6 地址超时")
	}
	publicIPv6Cache.addr = addr
	publicIPv6Cache.fetched = time.Now()
	return addr
}
