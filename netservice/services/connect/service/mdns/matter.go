package mdns

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net"
	"strings"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/miekg/dns"
	"golang.org/x/net/dns/dnsmessage"
)

// 扩展能力 matter（PROTOCOL.md §6.5）：浏览 Matter 的两种 DNS-SD 服务类型，把记录原样转述给访问端。
// 网关不解释 TXT 的内容，也不参与配网和控制。

const (
	matterKindCommissionable = "commissionable"
	matterKindOperational    = "operational"

	matterDefaultTimeout = 3000 * time.Millisecond
	matterMinTimeout     = 500 * time.Millisecond
	matterMaxTimeout     = 10000 * time.Millisecond
)

// matterKinds 是认识的类别，顺序固定；每一类对应一种 DNS-SD 服务类型。
var matterKinds = []struct{ kind, service string }{
	{matterKindCommissionable, "_matterc._udp"},
	{matterKindOperational, "_matter._tcp"},
}

// MatterDevice 是发现结果里的一台设备。字段名是线协议的一部分。
type MatterDevice struct {
	Kind      string            `json:"kind"`
	Instance  string            `json:"instance"`
	Host      string            `json:"host"`
	Port      int               `json:"port"`
	Addresses []string          `json:"addresses"`
	Txt       map[string]string `json:"txt"`
}

type matterRequest struct {
	// kinds 是要浏览的类别在 matterKinds 里的下标
	kinds   []int
	timeout time.Duration
}

// DiscoverMatter 处理 NewService{Type:"matter"}：浏览 timeout 这么久之后一次性应答。
func DiscoverMatter(stream net.Conn, service *models.NewService) error {
	defer stream.Close()
	req, err := parseMatterRequest(service.Config)
	if err != nil {
		return msg.WriteMsg(stream, &models.JsonResponse{Code: 1, Msg: "Failed", Result: err.Error()})
	}
	body, err := json.Marshal(map[string]interface{}{"devices": discoverMatter(req)})
	if err != nil {
		return err
	}
	return msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(body)})
}

// parseMatterRequest 解析请求的 Config。不是 JSON 对象、op 不认识时返回给访问端看的原因。
func parseMatterRequest(config string) (*matterRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(config), &fields); err != nil || fields == nil {
		return nil, errors.New("config is not a JSON object")
	}
	var op string
	if raw, ok := fields["op"]; !ok || json.Unmarshal(raw, &op) != nil || op != "discover" {
		return nil, errors.New("unknown op")
	}
	req := &matterRequest{timeout: matterDefaultTimeout}

	// kinds：缺省、空数组或不是数组 = 全部；不认识的取值忽略
	var wanted []interface{}
	if raw, ok := fields["kinds"]; ok && json.Unmarshal(raw, &wanted) == nil && len(wanted) > 0 {
		for i, k := range matterKinds {
			for _, w := range wanted {
				if w == k.kind {
					req.kinds = append(req.kinds, i)
					break
				}
			}
		}
	} else {
		for i := range matterKinds {
			req.kinds = append(req.kinds, i)
		}
	}

	var ms float64
	if raw, ok := fields["timeout"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, &ms) == nil {
		req.timeout = time.Duration(ms * float64(time.Millisecond))
		if ms < float64(matterMinTimeout/time.Millisecond) {
			req.timeout = matterMinTimeout
		} else if ms > float64(matterMaxTimeout/time.Millisecond) {
			req.timeout = matterMaxTimeout
		}
	}
	return req, nil
}

// discoverMatter 依次浏览各个类别（同一时刻只能有一次浏览），每一类平分 timeout。
// 返回的切片不为 nil：没有设备时 JSON 里是 []。
func discoverMatter(req *matterRequest) []MatterDevice {
	devices := []MatterDevice{}
	if len(req.kinds) == 0 {
		return devices
	}
	index := map[string]int{}
	share := req.timeout / time.Duration(len(req.kinds))
	for _, k := range req.kinds {
		kind := matterKinds[k]
		results, err := browseFor(kind.service, "local", share)
		if err != nil {
			log.Println("matter discover " + kind.service + ": " + err.Error())
			continue
		}
		for _, r := range results {
			device, ok := matterDeviceFrom(kind.kind, r)
			if !ok {
				continue
			}
			// 同一个实例在多块网卡上被发现：只列一次，地址合并
			key := kind.kind + "\x00" + strings.ToLower(device.Instance)
			if i, seen := index[key]; seen {
				devices[i].Addresses = mergeAddresses(devices[i].Addresses, device.Addresses)
				continue
			}
			index[key] = len(devices)
			devices = append(devices, device)
		}
	}
	return devices
}

// matterDeviceFrom 把一条浏览结果变成设备条目。没有端口（SRV 没有解析出来）的不要。
func matterDeviceFrom(kind string, r *models.MDNSResult) (MatterDevice, bool) {
	if r.Port <= 0 || r.Port > 0xffff {
		return MatterDevice{}, false
	}
	// 浏览库给出的实例名与 TXT 是 DNS 的表示格式（空格、非 ASCII 字节等被转义），还原成原文
	names, err := presentationToRaw([]string{r.Instance})
	if err != nil || len(names) != 1 || names[0] == "" {
		return MatterDevice{}, false
	}
	text, err := presentationToRaw(r.Text)
	if err != nil {
		return MatterDevice{}, false
	}
	device := MatterDevice{
		Kind:      kind,
		Instance:  names[0],
		Host:      strings.TrimRight(r.HostName, "."),
		Port:      r.Port,
		Addresses: []string{},
		Txt:       map[string]string{},
	}
	for _, item := range text {
		key, value, _ := strings.Cut(item, "=")
		if key == "" {
			continue
		}
		// 同名的键取第一个
		if _, dup := device.Txt[key]; !dup {
			device.Txt[key] = value
		}
	}
	for _, ip := range r.AddrIPv4 {
		device.Addresses = mergeAddresses(device.Addresses, []string{ip.String()})
	}
	for _, ip := range r.AddrIPv6 {
		device.Addresses = mergeAddresses(device.Addresses, []string{ip.String()})
	}
	return device, true
}

// mergeAddresses 把 more 里还没有的地址接到 have 后面。
func mergeAddresses(have, more []string) []string {
	for _, address := range more {
		found := false
		for _, h := range have {
			if h == address {
				found = true
				break
			}
		}
		if !found {
			have = append(have, address)
		}
	}
	return have
}

// presentationToRaw 把 DNS 表示格式的字符串（`\DDD`、`\X` 转义）还原成线上的原始内容。
// 转义规则由 DNS 库自己掌握：让它把这些字符串打包成一条 TXT 记录，再用不做转义的解析器读出来。
func presentationToRaw(escaped []string) ([]string, error) {
	if len(escaped) == 0 {
		return nil, nil
	}
	m := new(dns.Msg)
	m.Answer = []dns.RR{&dns.TXT{
		Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeTXT, Class: dns.ClassINET},
		Txt: escaped,
	}}
	packed, err := m.Pack()
	if err != nil {
		return nil, err
	}
	var parsed dnsmessage.Message
	if err := parsed.Unpack(packed); err != nil {
		return nil, err
	}
	if len(parsed.Answers) != 1 {
		return nil, errors.New("unexpected DNS message")
	}
	txt, ok := parsed.Answers[0].Body.(*dnsmessage.TXTResource)
	if !ok {
		return nil, errors.New("unexpected DNS record")
	}
	return txt.TXT, nil
}
