// Package seriallist 实现 NewService{Type:"serialList"}（PROTOCOL.md §6.7）：
// 列出网关主机上的串口和它们的 USB 标识，访问端据此认出 Zigbee、Z-Wave 协调器这类 USB 设备，
// 再用 ConnectSerialPort 打开。列出串口不打开串口，也不改变它的状态。
package seriallist

import (
	"encoding/json"
	"net"
	"sort"
	"strings"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// Port 是列表里的一个串口。字段名是线协议的一部分；拿不到的字符串为 ""。
type Port struct {
	// Name 原样交给 ConnectSerialPort.PortName 就能打开：/dev/ttyUSB0、/dev/cu.…、COM3。
	Name string `json:"name"`
	// Description、Manufacturer、SerialNumber 是 USB 描述符里的字符串。
	Description  string `json:"description"`
	Manufacturer string `json:"manufacturer"`
	SerialNumber string `json:"serialNumber"`
	// VID、PID 是 4 位大写十六进制；不是 USB 设备时为 ""。
	VID string `json:"vid"`
	PID string `json:"pid"`
}

// List 列出本机的串口，按名字排序。一个都没有时返回空切片（不是 nil）。
func List() ([]Port, error) {
	ports, err := listPorts()
	if err != nil {
		return nil, err
	}
	if ports == nil {
		ports = []Port{}
	}
	for i := range ports {
		ports[i].VID = normalizeID(ports[i].VID)
		ports[i].PID = normalizeID(ports[i].PID)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Name < ports[j].Name })
	return ports, nil
}

// Serve 一次性应答串口列表，然后关流。Config 被忽略；枚举失败时 Code 为 1，Msg 写原因（§6.7）。
func Serve(stream net.Conn, _ *models.NewService) error {
	defer stream.Close()
	ports, err := List()
	if err != nil {
		return msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: err.Error()})
	}
	body, err := json.Marshal(struct {
		Ports []Port `json:"ports"`
	}{ports})
	if err != nil {
		return err
	}
	return msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(body)})
}

// normalizeID 把 VID / PID 写成 4 位大写十六进制；不是合法的 16 位十六进制数时为 ""。
func normalizeID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(strings.TrimPrefix(id, "0x"), "0X")
	if id == "" || len(id) > 4 {
		return ""
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return ""
		}
	}
	return strings.ToUpper(strings.Repeat("0", 4-len(id)) + id)
}
