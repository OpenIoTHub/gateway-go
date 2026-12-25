package service

import (
	"encoding/json"
	"log"
	"net"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

const scanWorkers = 32

// ScanPort 并发探测一段 TCP 端口，返回开放端口的 JSON 数组。
// 旧实现在 default 分支里无限启动 scanner，扫完后协程堵在无缓冲通道上，调用方永远等不到结果。
func ScanPort(stream net.Conn, service *models.NewService) error {
	defer stream.Close()
	var config models.ScanPort
	if err := json.Unmarshal([]byte(service.Config), &config); err != nil {
		_ = msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: err.Error()})
		return err
	}
	start := config.StartPort
	if start < 1 {
		start = 1
	}
	end := config.EndPort
	if end > 65535 {
		end = 65535
	}
	if end < start {
		return msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: "[]"})
	}

	ports := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	open := make([]int, 0)
	host := config.Host
	for i := 0; i < scanWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for port := range ports {
				conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
				if err != nil {
					continue
				}
				conn.Close()
				mu.Lock()
				open = append(open, port)
				mu.Unlock()
			}
		}()
	}
	for port := start; port <= end; port++ {
		ports <- port
	}
	close(ports)
	wg.Wait()
	sort.Ints(open)

	rstByte, err := json.Marshal(&open)
	if err != nil {
		log.Println(err.Error())
		return err
	}
	err = msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(rstByte)})
	if err != nil {
		log.Println("写消息错误：")
		log.Println(err.Error())
	}
	return err
}
