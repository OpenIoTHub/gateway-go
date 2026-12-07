// Package mdns 实现 NewService{Type:"mDNSFind"}：在网关所在局域网里做一次 mDNS 浏览。
package mdns

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"sync"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/register"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/grandcat/zeroconf"
)

// serviceTypeEnumeration 是 DNS-SD 里"列出所有服务类型"用的元查询。
const serviceTypeEnumeration = "_services._dns-sd._udp"

// browseMu 让同一时刻只有一次浏览：多个 resolver 同时在 5353 上收发会互相干扰。
var browseMu sync.Mutex

// FindAllmDNS 浏览 config.Service，等 config.Second×250ms 后把结果连同手动注册的服务一起返回。
func FindAllmDNS(stream net.Conn, service *models.NewService) error {
	defer stream.Close()
	var config models.FindmDNS
	if err := json.Unmarshal([]byte(service.Config), &config); err != nil {
		log.Println("json.Unmarshal([]byte(service.Config), &config):" + err.Error())
		// 直接关流时访问端只能读到 unexpected EOF，分不出是配置错了还是会话断了。
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "invalid mDNSFind config"})
		return err
	}

	rst, err := browse(config)
	if err != nil {
		return err
	}
	registeredServices := register.GetRegisteredServices()
	if config.Service == serviceTypeEnumeration {
		//发现_services._dns-sd._udp类型的时候添加所有手动注册的类型
		seen := make(map[string]bool)
		for _, registered := range registeredServices {
			if seen[registered.Service] {
				continue
			}
			seen[registered.Service] = true
			rst = append(rst, &models.MDNSResult{
				Instance: registered.Service + ".local",
				Service:  serviceTypeEnumeration,
				Domain:   "local",
			})
		}
	} else {
		for i := range registeredServices {
			rst = append(rst, &registeredServices[i])
		}
	}
	rstByte, err := json.Marshal(&rst)
	if err != nil {
		log.Println(err.Error())
		return err
	}
	err = msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(rstByte)})
	if err != nil {
		log.Println("写消息错误：" + err.Error())
	}
	return err
}

// browse 做一次限时的 mDNS 浏览。本机没有可用的组播网卡时返回空结果而不是错误，
// 这样手动注册的服务仍然能返回给访问端。
func browse(config models.FindmDNS) ([]*models.MDNSResult, error) {
	//TODO 发现时间
	return browseFor(config.Service, config.Domain, time.Millisecond*time.Duration(config.Second)*250)
}

// browseFor 浏览 service 这种服务类型，持续 timeOut。
func browseFor(service, domain string, timeOut time.Duration) ([]*models.MDNSResult, error) {
	browseMu.Lock()
	defer browseMu.Unlock()
	rst := make([]*models.MDNSResult, 0)
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		log.Println("zeroconf.NewResolver:" + err.Error())
		return rst, nil
	}
	entries := make(chan *zeroconf.ServiceEntry)
	browsed := make(chan struct{})
	go func() {
		defer close(browsed)
		for entry := range entries {
			//TODO 去掉记录中ip不是本网段的ip
			rst = append(rst, &models.MDNSResult{
				Instance: entry.Instance,
				Service:  entry.Service,
				Domain:   entry.Domain,
				HostName: entry.HostName,
				Port:     entry.Port,
				Text:     entry.Text,
				TTL:      entry.TTL,
				AddrIPv4: entry.AddrIPv4,
				AddrIPv6: entry.AddrIPv6,
			})
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), timeOut)
	defer cancel()
	if err := resolver.Browse(ctx, service, domain, entries); err != nil {
		// 本机没有组播权限或没有可用网卡时，浏览失败不能让整个请求没有应答：
		// 访问端会把「流被直接关掉」看成 unexpected EOF。已经登记的服务仍然要返回。
		log.Println("resolver.Browse:" + err.Error())
		cancel()
		select {
		case <-browsed:
		case <-time.After(time.Second):
		}
		return rst, nil
	}
	go queryEveryInterface(ctx, service, domain)
	<-ctx.Done()
	// zeroconf 在 ctx 结束后关闭 entries；等收集协程读完，rst 才不会再被写
	<-browsed
	return rst, nil
}
