package ble

import (
	"encoding/binary"
	"fmt"
)

// Linux 内核蓝牙管理接口（mgmt，BlueZ 源码 doc/mgmt-api.txt）的报文。
// 解析放在没有构建标签的文件里，在任何平台上都能测试；套接字在 mgmt_linux.go。
const (
	mgmtHeaderSize = 6
	mgmtIndexNone  = 0xffff

	mgmtEvCmdComplete = 0x0001
	mgmtEvCmdStatus   = 0x0002
	mgmtEvDeviceFound = 0x0012

	// mgmtOpReadAdvFeatures 只有受信任的套接字（CAP_NET_ADMIN）能发；
	// 用它探测这个套接字收不收得到 Device Found 事件，它本身不改变控制器的状态。
	mgmtOpReadAdvFeatures = 0x003d

	mgmtStatusUnknownCommand   = 0x01
	mgmtStatusPermissionDenied = 0x14

	mgmtAddrLEPublic = 0x01
	mgmtAddrLERandom = 0x02

	mgmtDevFoundNotConnectable = 1 << 2
	mgmtDevFoundScanRsp        = 1 << 5

	// Device Found 的参数：地址 6、地址类型 1、RSSI 1、标志 4、数据长度 2，之后是数据。
	deviceFoundHeader = 14
)

// mgmtCommand 编出一条 mgmt 命令。
func mgmtCommand(opcode, index uint16, params []byte) []byte {
	b := make([]byte, mgmtHeaderSize, mgmtHeaderSize+len(params))
	binary.LittleEndian.PutUint16(b[0:], opcode)
	binary.LittleEndian.PutUint16(b[2:], index)
	binary.LittleEndian.PutUint16(b[4:], uint16(len(params)))
	return append(b, params...)
}

// parseMgmtPacket 拆开一个 mgmt 报文：事件码、控制器序号（hciN 的 N）、参数。
func parseMgmtPacket(p []byte) (event, index uint16, params []byte, ok bool) {
	if len(p) < mgmtHeaderSize {
		return 0, 0, nil, false
	}
	n := int(binary.LittleEndian.Uint16(p[4:]))
	if len(p) < mgmtHeaderSize+n {
		return 0, 0, nil, false
	}
	return binary.LittleEndian.Uint16(p[0:]), binary.LittleEndian.Uint16(p[2:]), p[mgmtHeaderSize : mgmtHeaderSize+n], true
}

// commandResult 从 Command Complete / Command Status 事件里取出命令码和状态。
func commandResult(event uint16, params []byte) (opcode uint16, status byte, ok bool) {
	if (event != mgmtEvCmdComplete && event != mgmtEvCmdStatus) || len(params) < 3 {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint16(params), params[2], true
}

// parseDeviceFound 把 Device Found 事件解成一次广播。经典蓝牙的查询结果返回 ok=false。
//
// 内核把主动扫描时的广播和随后的扫描应答合成一个事件，数据是两者首尾相接，分界已经丢了，
// 所以 Data 是合在一起的字节；只有单独到达的扫描应答（标志 SCAN_RSP）放进 ScanResponse。
func parseDeviceFound(params []byte) (*Advertisement, bool) {
	if len(params) < deviceFoundHeader {
		return nil, false
	}
	var addressType string
	switch params[6] {
	case mgmtAddrLEPublic:
		addressType = AddressPublic
	case mgmtAddrLERandom:
		addressType = AddressRandom
	default:
		return nil, false
	}
	flags := binary.LittleEndian.Uint32(params[8:])
	n := int(binary.LittleEndian.Uint16(params[12:]))
	if len(params) < deviceFoundHeader+n {
		return nil, false
	}
	data := make([]byte, n)
	copy(data, params[deviceFoundHeader:])
	adv := &Advertisement{
		Address:     formatAddressLE(params[0:6]),
		AddressType: addressType,
		RSSI:        int(int8(params[7])),
		Connectable: flags&mgmtDevFoundNotConnectable == 0,
	}
	if flags&mgmtDevFoundScanRsp != 0 {
		adv.Data = []byte{}
		adv.ScanResponse = data
	} else {
		adv.Data = data
	}
	return adv, true
}

// formatAddressLE 把内核里小端存放的 6 字节地址写成 AA:BB:CC:DD:EE:FF。
func formatAddressLE(b []byte) string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", b[5], b[4], b[3], b[2], b[1], b[0])
}
