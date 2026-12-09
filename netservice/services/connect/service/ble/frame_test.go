package ble

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestFrameCodec(t *testing.T) {
	frame, err := encodeFrame(map[string]interface{}{"id": 1, "ok": true})
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]byte{0, 0, 0, 18}, `{"id":1,"ok":true}`...); !bytes.Equal(frame, want) {
		t.Fatalf("encodeFrame = %q, 期望 %q", frame, want)
	}
	body, err := readFrame(bytes.NewReader(frame))
	if err != nil || string(body) != `{"id":1,"ok":true}` {
		t.Fatalf("readFrame = %q, %v", body, err)
	}

	// 正好 64 KiB 可以，再多一个字节不行
	max := append([]byte{0, 1, 0, 0}, bytes.Repeat([]byte{' '}, maxFrame)...)
	if body, err := readFrame(bytes.NewReader(max)); err != nil || len(body) != maxFrame {
		t.Fatalf("64 KiB 的帧: %d, %v", len(body), err)
	}
	for _, prefix := range [][]byte{{0, 0, 0, 0}, {0, 1, 0, 1}, {0xff, 0xff, 0xff, 0xff}} {
		if _, err := readFrame(bytes.NewReader(prefix)); !errors.Is(err, errFrameSize) {
			t.Fatalf("长度 %x: %v", prefix, err)
		}
	}
	if _, err := readFrame(bytes.NewReader([]byte{0, 0, 0, 5, '{'})); err != io.ErrUnexpectedEOF {
		t.Fatalf("截断的帧: %v", err)
	}
	if _, err := readFrame(bytes.NewReader(nil)); err != io.EOF {
		t.Fatalf("流结束: %v", err)
	}
	if _, err := encodeFrame(strings.Repeat("x", maxFrame)); !errors.Is(err, errTooLarge) {
		t.Fatalf("超过一帧的内容: %v", err)
	}
	if n := binary.BigEndian.Uint32(frame); n != uint32(len(frame)-4) {
		t.Fatalf("长度前缀 %d", n)
	}
}

func TestParseCommand(t *testing.T) {
	for _, bad := range []string{`[1]`, `"scan"`, `null`, `1`, `{`, ``} {
		if _, err := parseCommand([]byte(bad)); !errors.Is(err, errNotObject) {
			t.Errorf("parseCommand(%q) = %v", bad, err)
		}
	}
	c, err := parseCommand([]byte(`{"id":7,"op":"read","conn":2,"handle":3}`))
	if err != nil || string(c.id) != "7" || c.op != "read" {
		t.Fatalf("%+v %v", c, err)
	}
	if conn, e := c.conn(); e != nil || conn != 2 {
		t.Fatalf("conn = %d %v", conn, e)
	}
	if h, e := c.handle(); e != nil || h != 3 {
		t.Fatalf("handle = %d %v", h, e)
	}
	// 不是整数的 id 不带回应答
	for _, body := range []string{`{"id":"7","op":"scan"}`, `{"id":1.5,"op":"scan"}`, `{"op":"scan"}`, `{"id":null}`} {
		c, err := parseCommand([]byte(body))
		if err != nil || c.id != nil {
			t.Errorf("%s: id = %s, %v", body, c.id, err)
		}
	}

	// 值类型不对的字段按字段缺失处理（§6.6）：可选的取缺省值，必填的回 bad_request
	c, _ = parseCommand([]byte(`{"id":1,"active":"yes","response":0,"enable":null,"handle":0,"value":"0A0b","bad":"0g","address":"aa:bb:cc:dd:ee:ff","addressType":"static","timeout":2.5,"conn":"1"}`))
	if c.boolean("active", false) {
		t.Error("active 不是 bool 时应当按缺省的 false")
	}
	if !c.boolean("response", true) {
		t.Error("response 不是 bool 时应当按缺省的 true")
	}
	if _, e := c.requiredBool("enable"); e == nil || e.Code != CodeBadRequest {
		t.Errorf("enable 是 null 应当按缺失回 bad_request: %v", e)
	}
	if _, e := c.requiredBool("indicate"); e == nil {
		t.Error("缺少必填的 bool 应当是 bad_request")
	}
	if _, e := c.handle(); e == nil || e.Code != CodeBadRequest {
		t.Errorf("句柄 0: %v", e)
	}
	if v, e := c.bytes("value"); e != nil || !bytes.Equal(v, []byte{0x0a, 0x0b}) {
		t.Errorf("value = %x %v", v, e)
	}
	if _, e := c.bytes("bad"); e == nil {
		t.Error("不是十六进制应当是 bad_request")
	}
	if a, e := c.address(); e != nil || a != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("address = %q %v", a, e)
	}
	if _, e := c.addressType(); e == nil || e.Code != CodeBadRequest {
		t.Error("addressType 只能是 public / random")
	}
	if _, ok := c.integer("timeout"); ok {
		t.Error("timeout 不是整数应当按缺失处理")
	}
	if _, e := c.conn(); e == nil || e.Code != CodeBadRequest {
		t.Errorf("conn 是字符串应当按缺失回 bad_request: %v", e)
	}

	// addressType 可以省略，类型不对也按省略处理
	for _, body := range []string{`{"id":1}`, `{"id":1,"addressType":4}`, `{"id":1,"addressType":null}`} {
		c, _ = parseCommand([]byte(body))
		if typ, e := c.addressType(); e != nil || typ != "" {
			t.Errorf("%s: addressType = %q %v", body, typ, e)
		}
	}
	c, _ = parseCommand([]byte(`{"id":1,"addressType":"random"}`))
	if typ, e := c.addressType(); e != nil || typ != AddressRandom {
		t.Errorf("addressType = %q %v", typ, e)
	}
}

func TestNormalizeAddressAndUUID(t *testing.T) {
	for in, want := range map[string]string{
		"aa:bb:cc:dd:ee:ff": "AA:BB:CC:DD:EE:FF",
		"01:23:45:67:89:AB": "01:23:45:67:89:AB",
		"01-23-45-67-89-AB": "",
		"01:23:45:67:89":    "",
		"01:23:45:67:89:AG": "",
	} {
		got, ok := normalizeAddress(in)
		if (want == "") == ok || got != want {
			t.Errorf("normalizeAddress(%q) = %q %v", in, got, ok)
		}
	}
	for in, want := range map[string]string{
		"2A19":                                 "00002a19-0000-1000-8000-00805f9b34fb",
		"0x180f":                               "0000180f-0000-1000-8000-00805f9b34fb",
		"0000FE95":                             "0000fe95-0000-1000-8000-00805f9b34fb",
		"CBA20D00-224D-11E6-9FB8-0002A5D5C51B": "cba20d00-224d-11e6-9fb8-0002a5d5c51b",
	} {
		if got := normalizeUUID(in); got != want {
			t.Errorf("normalizeUUID(%q) = %q", in, got)
		}
	}
}
