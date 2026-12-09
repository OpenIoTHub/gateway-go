package ble

import (
	"encoding/binary"
	"encoding/hex"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"
)

// AD 类型（Assigned Numbers 2.3）。
const (
	adFlags            = 0x01
	adUUID16Complete   = 0x03
	adUUID32Complete   = 0x05
	adUUID128Complete  = 0x07
	adNameComplete     = 0x09
	adTxPower          = 0x0a
	adServiceData16    = 0x16
	adAppearance       = 0x19
	adServiceData32    = 0x20
	adServiceData128   = 0x21
	adManufacturerData = 0xff
)

// maxADPayload 是一个 AD 结构里类型之后最多的字节数（长度字段是一个字节，含类型）。
const maxADPayload = 254

// advFields 是控制器协议栈解析过的广播内容（BlueZ 的 Device1 属性），
// 用来在拿不到原始字节时拼回 AD 结构。
type advFields struct {
	Flags []byte
	Name  string
	// UUIDs 是 128 位的字符串形式
	UUIDs            []string
	TxPower          *int
	Appearance       *uint16
	ManufacturerData map[uint16][]byte
	// ServiceData 的键是 128 位的 UUID 字符串
	ServiceData map[string][]byte
	// Other 是协议栈没有单独解析的 AD 类型 → 内容
	Other map[byte][]byte
}

// encode 按 AD 结构拼出字节：标志、UUID 列表、名字、发射功率、外观、服务数据、厂商数据、其余类型。
// 这是近似的原始广播：顺序、UUID 列表是否完整、名字是完整还是缩写都已经丢失（见 G1 文档）。
func (f *advFields) encode() []byte {
	var out []byte
	add := func(typ byte, payload []byte) {
		if len(payload) > maxADPayload {
			return
		}
		out = append(out, byte(len(payload)+1), typ)
		out = append(out, payload...)
	}
	if len(f.Flags) > 0 {
		add(adFlags, f.Flags)
	}
	var u16, u32, u128 []byte
	for _, u := range f.UUIDs {
		b, ok := shortUUID(u)
		if !ok {
			continue
		}
		switch len(b) {
		case 2:
			u16 = append(u16, b...)
		case 4:
			u32 = append(u32, b...)
		default:
			u128 = append(u128, b...)
		}
	}
	for _, list := range []struct {
		typ  byte
		data []byte
		size int
	}{{adUUID16Complete, u16, 2}, {adUUID32Complete, u32, 4}, {adUUID128Complete, u128, 16}} {
		limit := maxADPayload / list.size * list.size
		for data := list.data; len(data) > 0; {
			n := len(data)
			if n > limit {
				n = limit
			}
			add(list.typ, data[:n])
			data = data[n:]
		}
	}
	if f.Name != "" {
		name := []byte(f.Name)
		if len(name) > maxADPayload {
			name = name[:maxADPayload]
		}
		add(adNameComplete, name)
	}
	if f.TxPower != nil {
		add(adTxPower, []byte{byte(int8(*f.TxPower))})
	}
	if f.Appearance != nil {
		add(adAppearance, binary.LittleEndian.AppendUint16(nil, *f.Appearance))
	}
	uuids := make([]string, 0, len(f.ServiceData))
	for u := range f.ServiceData {
		uuids = append(uuids, u)
	}
	sort.Strings(uuids)
	for _, u := range uuids {
		b, ok := shortUUID(u)
		if !ok {
			continue
		}
		typ := byte(adServiceData128)
		switch len(b) {
		case 2:
			typ = adServiceData16
		case 4:
			typ = adServiceData32
		}
		add(typ, append(b, f.ServiceData[u]...))
	}
	ids := make([]int, 0, len(f.ManufacturerData))
	for id := range f.ManufacturerData {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	for _, id := range ids {
		add(adManufacturerData, append(binary.LittleEndian.AppendUint16(nil, uint16(id)), f.ManufacturerData[uint16(id)]...))
	}
	types := make([]int, 0, len(f.Other))
	for t := range f.Other {
		types = append(types, int(t))
	}
	sort.Ints(types)
	for _, t := range types {
		add(byte(t), f.Other[byte(t)])
	}
	return out
}

// shortUUID 把 128 位的 UUID 字符串编成广播里的小端字节：基于蓝牙基础 UUID 的写成 2 或 4 字节。
func shortUUID(s string) ([]byte, bool) {
	s = normalizeUUID(s)
	if strings.HasSuffix(s, baseUUIDSuffix) && len(s) == 36 {
		v, err := hex.DecodeString(s[:8])
		if err != nil {
			return nil, false
		}
		if v[0] == 0 && v[1] == 0 {
			return []byte{v[3], v[2]}, true
		}
		return []byte{v[3], v[2], v[1], v[0]}, true
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(raw) != 16 {
		return nil, false
	}
	for i, j := 0, len(raw)-1; i < j; i, j = i+1, j-1 {
		raw[i], raw[j] = raw[j], raw[i]
	}
	return raw, true
}

const (
	// dedupWindow：同一地址、内容完全相同的广播在这么久之内只转发一次（§6.6 允许）。
	dedupWindow = time.Second
	// dedupLimit 是记录的地址数上限，满了清空重来。
	dedupLimit = 4096
)

// dedup 丢掉 1 秒之内重复的广播；内容一变就放行。
type dedup struct {
	mu   sync.Mutex
	seen map[string]dedupEntry
	now  func() time.Time
}

type dedupEntry struct {
	sum  uint64
	time time.Time
}

func newDedup() *dedup {
	return &dedup{seen: map[string]dedupEntry{}, now: time.Now}
}

// fresh 报告这次广播要不要转发。
func (d *dedup) fresh(adv *Advertisement) bool {
	h := fnv.New64a()
	h.Write([]byte(adv.AddressType))
	h.Write(adv.Data)
	if adv.ScanResponse != nil {
		h.Write([]byte{0xff})
		h.Write(adv.ScanResponse)
	}
	if adv.Connectable {
		h.Write([]byte{1})
	}
	sum := h.Sum64()
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.seen[adv.Address]; ok && e.sum == sum && now.Sub(e.time) < dedupWindow {
		return false
	}
	if len(d.seen) >= dedupLimit {
		d.seen = map[string]dedupEntry{}
	}
	d.seen[adv.Address] = dedupEntry{sum: sum, time: now}
	return true
}
