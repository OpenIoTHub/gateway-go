package ble

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

func TestShortUUID(t *testing.T) {
	for in, want := range map[string]string{
		"0000fe95-0000-1000-8000-00805f9b34fb": "95fe",
		"0000FCD2-0000-1000-8000-00805F9B34FB": "d2fc",
		"12345678-0000-1000-8000-00805f9b34fb": "78563412",
		"cba20d00-224d-11e6-9fb8-0002a5d5c51b": "1bc5d5a50200b89fe6114d22000da2cb",
		"181a":                                 "1a18",
	} {
		b, ok := shortUUID(in)
		if !ok || hex.EncodeToString(b) != want {
			t.Errorf("shortUUID(%q) = %x %v, 期望 %s", in, b, ok, want)
		}
	}
	if _, ok := shortUUID("not-a-uuid"); ok {
		t.Error("不是 UUID 应当失败")
	}
}

func TestEncodeAdvertisingData(t *testing.T) {
	tx := -4
	appearance := uint16(0x03c0)
	f := advFields{
		Flags: []byte{0x06},
		Name:  "LYWSD03MMC",
		UUIDs: []string{
			"0000fe95-0000-1000-8000-00805f9b34fb",
			"0000181a-0000-1000-8000-00805f9b34fb",
			"cba20d00-224d-11e6-9fb8-0002a5d5c51b",
		},
		TxPower:          &tx,
		Appearance:       &appearance,
		ManufacturerData: map[uint16][]byte{0x0969: {0x01, 0x02}, 0x004c: {0x10}},
		ServiceData:      map[string][]byte{"0000fcd2-0000-1000-8000-00805f9b34fb": {0x40, 0x00, 0x01}},
		Other:            map[byte][]byte{0x26: {0x01}},
	}
	want := "020106" + // 标志
		"050395fe1a18" + // 16 位 UUID 列表
		"11071bc5d5a50200b89fe6114d22000da2cb" + // 128 位 UUID 列表
		"0b094c5957534430334d4d43" + // 完整名字
		"020afc" + // 发射功率 -4
		"0319c003" + // 外观
		"0616d2fc400001" + // 服务数据（BTHome）
		"04ff4c0010" + // 厂商数据，按厂商号排序
		"05ff69090102" +
		"022601" // 其余类型
	if got := hex.EncodeToString(f.encode()); got != want {
		t.Fatalf("encode =\n%s\n期望\n%s", got, want)
	}
	if got := (&advFields{}).encode(); len(got) != 0 {
		t.Fatalf("没有内容时应当是空的: %x", got)
	}
	// 一个 AD 结构最多 254 字节内容：UUID 列表分成几段，放不下的厂商数据不写
	var many []string
	for i := 0; i < 200; i++ {
		many = append(many, normalizeUUID(hex.EncodeToString([]byte{0x10, byte(i)})))
	}
	out := (&advFields{UUIDs: many, ManufacturerData: map[uint16][]byte{1: make([]byte, 300)}}).encode()
	for i := 0; i < len(out); {
		n := int(out[i])
		if n == 0 || i+1+n > len(out) {
			t.Fatalf("在 %d 处的 AD 结构长度 %d 不对", i, n)
		}
		if out[i+1] == adManufacturerData {
			t.Fatal("超长的厂商数据应当被跳过")
		}
		i += 1 + n
	}
	if len(out) != 2*200+2*2 {
		t.Fatalf("200 个 16 位 UUID 应当分成两段: %d 字节", len(out))
	}
}

func TestDedup(t *testing.T) {
	d := newDedup()
	now := time.Unix(1764738000, 0)
	d.now = func() time.Time { return now }
	adv := &Advertisement{Address: "A4:C1:38:00:11:22", AddressType: AddressPublic, RSSI: -60, Data: []byte{1, 2}}
	if !d.fresh(adv) {
		t.Fatal("第一次应当转发")
	}
	// 内容相同（RSSI 变了不算）：1 秒之内丢掉
	now = now.Add(500 * time.Millisecond)
	if d.fresh(&Advertisement{Address: adv.Address, AddressType: AddressPublic, RSSI: -70, Data: []byte{1, 2}}) {
		t.Fatal("1 秒之内内容相同的广播应当丢掉")
	}
	// 内容一变就转发
	if !d.fresh(&Advertisement{Address: adv.Address, AddressType: AddressPublic, Data: []byte{1, 3}}) {
		t.Fatal("内容变了应当转发")
	}
	if !d.fresh(&Advertisement{Address: adv.Address, AddressType: AddressPublic, Data: []byte{1, 3}, ScanResponse: []byte{}}) {
		t.Fatal("多了扫描应答也是内容变了")
	}
	// 别的地址不受影响，超过 1 秒又转发
	if !d.fresh(&Advertisement{Address: "A4:C1:38:00:11:23", AddressType: AddressPublic, Data: []byte{1, 3}, ScanResponse: []byte{}}) {
		t.Fatal("别的地址应当转发")
	}
	now = now.Add(time.Second)
	if !d.fresh(&Advertisement{Address: adv.Address, AddressType: AddressPublic, Data: []byte{1, 3}, ScanResponse: []byte{}}) {
		t.Fatal("超过 1 秒应当再转发")
	}
	if !bytes.Equal(adv.Data, []byte{1, 2}) {
		t.Fatal("dedup 不能改广播内容")
	}
}
