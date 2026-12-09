package ble

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestMgmtCommand(t *testing.T) {
	if got := hex.EncodeToString(mgmtCommand(mgmtOpReadAdvFeatures, 0, nil)); got != "3d0000000000" {
		t.Fatalf("mgmtCommand = %s", got)
	}
	if got := hex.EncodeToString(mgmtCommand(0x0023, 1, []byte{6})); got != "230001000100"+"06" {
		t.Fatalf("mgmtCommand = %s", got)
	}
}

func TestParseMgmtPacket(t *testing.T) {
	// Command Status：READ_ADV_FEATURES 权限不够
	event, index, params, ok := parseMgmtPacket([]byte{0x02, 0x00, 0x00, 0x00, 0x03, 0x00, 0x3d, 0x00, 0x14})
	if !ok || event != mgmtEvCmdStatus || index != 0 || len(params) != 3 {
		t.Fatalf("%x %d %x %v", event, index, params, ok)
	}
	if opcode, status, ok := commandResult(event, params); !ok || opcode != mgmtOpReadAdvFeatures || status != mgmtStatusPermissionDenied {
		t.Fatalf("commandResult = %x %x %v", opcode, status, ok)
	}
	if _, _, ok := commandResult(mgmtEvDeviceFound, params); ok {
		t.Fatal("Device Found 不是命令结果")
	}
	for _, bad := range [][]byte{{0x02, 0x00}, {0x02, 0x00, 0x00, 0x00, 0x05, 0x00, 0x3d}} {
		if _, _, _, ok := parseMgmtPacket(bad); ok {
			t.Fatalf("parseMgmtPacket(%x) 应当失败", bad)
		}
	}
}

func deviceFound(addr []byte, addrType byte, rssi int8, flags uint32, eir []byte) []byte {
	p := append([]byte(nil), addr...)
	p = append(p, addrType, byte(rssi), byte(flags), byte(flags>>8), byte(flags>>16), byte(flags>>24), byte(len(eir)), byte(len(eir)>>8))
	return append(p, eir...)
}

func TestParseDeviceFound(t *testing.T) {
	addr := []byte{0x22, 0x11, 0x00, 0x38, 0xc1, 0xa4} // 小端：A4:C1:38:00:11:22
	eir := []byte{0x02, 0x01, 0x06, 0x03, 0xff, 0x4c, 0x00}
	adv, ok := parseDeviceFound(deviceFound(addr, mgmtAddrLEPublic, -58, 0, eir))
	if !ok || adv.Address != "A4:C1:38:00:11:22" || adv.AddressType != AddressPublic || adv.RSSI != -58 ||
		!adv.Connectable || !bytes.Equal(adv.Data, eir) || adv.ScanResponse != nil {
		t.Fatalf("adv = %+v", adv)
	}
	adv, ok = parseDeviceFound(deviceFound(addr, mgmtAddrLERandom, -90, mgmtDevFoundNotConnectable, nil))
	if !ok || adv.AddressType != AddressRandom || adv.Connectable || len(adv.Data) != 0 || adv.Data == nil {
		t.Fatalf("adv = %+v", adv)
	}
	// 单独到达的扫描应答
	adv, ok = parseDeviceFound(deviceFound(addr, mgmtAddrLERandom, -70, mgmtDevFoundScanRsp, eir))
	if !ok || len(adv.Data) != 0 || !bytes.Equal(adv.ScanResponse, eir) {
		t.Fatalf("adv = %+v", adv)
	}
	// 经典蓝牙的查询结果、截断的事件
	if _, ok := parseDeviceFound(deviceFound(addr, 0x00, -40, 0, eir)); ok {
		t.Fatal("BR/EDR 不是广播")
	}
	if _, ok := parseDeviceFound(deviceFound(addr, mgmtAddrLEPublic, -40, 0, eir)[:16]); ok {
		t.Fatal("截断的事件应当失败")
	}
}
