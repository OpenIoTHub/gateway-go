package ble

import (
	"net"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// Available 报告本机此刻有没有可用的蓝牙控制器：没有时能力清单里不列 ble。
func Available() bool {
	b := platformBackend()
	return b != nil && b.Ready() == nil
}

// Connections 是能力参数 connections：同时能保持的 GATT 连接数。
func Connections() int {
	if b := platformBackend(); b != nil {
		return b.Connections()
	}
	return 0
}

// Active 是能力参数 active：是否支持主动扫描。
func Active() bool {
	if b := platformBackend(); b != nil {
		return b.Active()
	}
	return false
}

// Raw 是能力参数 raw：adv 的 data 是不是原始字节。
func Raw() bool {
	if b := platformBackend(); b != nil {
		return b.Raw()
	}
	return false
}

// Serve 处理 NewService{Type:"ble"}。Config 目前没有定义字段，忽略。
func Serve(stream net.Conn, _ *models.NewService) error {
	b := platformBackend()
	if b == nil {
		defer stream.Close()
		return msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: "Bluetooth is not available on this platform"})
	}
	return serve(stream, b)
}
