//go:build linux && !android

package ble

import (
	"encoding/hex"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestAdvFromProps(t *testing.T) {
	props := map[string]dbus.Variant{
		"Address":          dbus.MakeVariant("a4:c1:38:00:11:22"),
		"AddressType":      dbus.MakeVariant("public"),
		"RSSI":             dbus.MakeVariant(int16(-61)),
		"AdvertisingFlags": dbus.MakeVariant([]byte{0x06}),
		"ServiceData": dbus.MakeVariant(map[string]dbus.Variant{
			"0000fcd2-0000-1000-8000-00805f9b34fb": dbus.MakeVariant([]byte{0x40, 0x01, 0x64}),
		}),
		"ManufacturerData": dbus.MakeVariant(map[uint16]dbus.Variant{0x004c: dbus.MakeVariant([]byte{0x02})}),
		"Connectable":      dbus.MakeVariant(false),
	}
	adv, ok := advFromProps(props)
	if !ok {
		t.Fatal("有 RSSI 的设备应当拼出广播")
	}
	if adv.Address != "A4:C1:38:00:11:22" || adv.AddressType != AddressPublic || adv.RSSI != -61 || adv.Connectable ||
		hex.EncodeToString(adv.Data) != "020106"+"0616d2fc400164"+"04ff4c0002" || adv.ScanResponse != nil {
		t.Fatalf("adv = %+v %x", adv, adv.Data)
	}
	delete(props, "RSSI")
	if _, ok := advFromProps(props); ok {
		t.Fatal("没有 RSSI（不是刚扫到的）不应当拼出广播")
	}
	props["RSSI"] = dbus.MakeVariant(int16(-50))
	delete(props, "Connectable")
	if adv, ok := advFromProps(props); !ok || !adv.Connectable {
		t.Fatal("BlueZ 不报告 Connectable 时按可以连接处理")
	}
	props["AddressType"] = dbus.MakeVariant("br/edr")
	if _, ok := advFromProps(props); ok {
		t.Fatal("不认识的地址类型不应当拼出广播")
	}
}

type recordingScanner struct{ advs []*Advertisement }

func (r *recordingScanner) Advertisement(adv *Advertisement) { r.advs = append(r.advs, adv) }

// 单独到来的扫描应答：这个地址还没有广播时 data 为 ""，否则配上最近一份广播（§6.6）；
// 广播里的地址类型记下来，connect 省略 addressType 时用。
func TestPublishPairsScanResponses(t *testing.T) {
	b := newBlueZ()
	sc := &recordingScanner{}
	b.scanners[sc] = true
	b.publish(&Advertisement{Address: "C0:00:00:00:00:01", AddressType: AddressRandom, Data: []byte{}, ScanResponse: []byte{0x0a}})
	b.publish(&Advertisement{Address: "C0:00:00:00:00:01", AddressType: AddressRandom, Data: []byte{0x02, 0x01, 0x06}})
	b.publish(&Advertisement{Address: "C0:00:00:00:00:01", AddressType: AddressRandom, Data: []byte{}, ScanResponse: []byte{0x0b}})
	if len(sc.advs) != 3 {
		t.Fatalf("收到 %d 条", len(sc.advs))
	}
	if len(sc.advs[0].Data) != 0 || hex.EncodeToString(sc.advs[2].Data) != "020106" || hex.EncodeToString(sc.advs[2].ScanResponse) != "0b" {
		t.Fatalf("advs = %+v %+v", sc.advs[0], sc.advs[2])
	}
	if got := b.seen["C0:00:00:00:00:01"].addressType; got != AddressRandom {
		t.Fatalf("记下的地址类型 = %q", got)
	}
}

func TestPickAdapter(t *testing.T) {
	objs := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		"/org/bluez/hci0":                       {ifaceAdapter: {"Powered": dbus.MakeVariant(false)}},
		"/org/bluez/hci1":                       {ifaceAdapter: {"Powered": dbus.MakeVariant(true)}},
		"/org/bluez/hci1/dev_A4_C1_38_00_11_22": {ifaceDevice: {}},
	}
	if p, powered := pickAdapter(objs); p != "/org/bluez/hci1" || !powered {
		t.Fatalf("开着的控制器优先: %s %v", p, powered)
	}
	delete(objs, "/org/bluez/hci1")
	if p, powered := pickAdapter(objs); p != "/org/bluez/hci0" || powered {
		t.Fatalf("只有关着的控制器: %s %v", p, powered)
	}
	if p, _ := pickAdapter(nil); p != "" {
		t.Fatalf("没有控制器: %s", p)
	}
}
