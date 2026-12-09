// Package ble 实现扩展能力 ble（PROTOCOL.md §6.6）：网关把自己的蓝牙控制器借给访问端，
// 原样转发收到的广播，按访问端的指令建立 GATT 连接、读写属性、转发通知。
// 网关不认识任何设备，不解析广播内容，不做配对与绑定，不保存任何蓝牙凭据。
//
// 线格式、指令解析和每条流的会话与平台无关（本包里没有构建标签的文件）；
// 控制器由 Backend 提供，Linux 上是 BlueZ（bluez_linux.go），其余平台没有。
package ble

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 应答里的错误代码（§6.6）。访问端把不认识的代码当作 failed。
const (
	CodeBadRequest   = "bad_request"
	CodeBusy         = "busy"
	CodeNotConnected = "not_connected"
	CodeTimeout      = "timeout"
	CodeGATT         = "gatt"
	CodeFailed       = "failed"
)

// ATT 错误码（Core Spec Vol 3 Part F 3.4.1.1），只列出本包用到的。
const (
	attInvalidHandle      = 0x01
	attReadNotPermitted   = 0x02
	attWriteNotPermitted  = 0x03
	attInsufficientAuthen = 0x05
	attRequestNotSupport  = 0x06
	attInvalidOffset      = 0x07
	attInsufficientAuthor = 0x08
	attInvalidValueLength = 0x0d
)

// Error 是一条指令失败的原因，原样写进应答。Code 为 gatt 时 ATT 是对端回的 ATT 错误码。
type Error struct {
	Code    string
	ATT     int
	Message string
}

func (e *Error) Error() string {
	if e.Code == CodeGATT {
		return fmt.Sprintf("%s (ATT error 0x%02x): %s", e.Code, e.ATT, e.Message)
	}
	return e.Code + ": " + e.Message
}

// Errorf 生成一个带代码的错误。
func Errorf(code, format string, args ...interface{}) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ATTError 生成对端回了 ATT 错误时的错误。
func ATTError(att int, message string) *Error {
	return &Error{Code: CodeGATT, ATT: att, Message: message}
}

// asError 把任意错误归到协议的错误代码上：超时是 timeout，其余没有归类的是 failed。
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Errorf(CodeTimeout, "operation timed out")
	}
	return Errorf(CodeFailed, "%s", err.Error())
}

// command 是访问端发来的一条指令：{"id":n,"op":"…",字段…}。
type command struct {
	// id 原样带回应答；不是 JSON 整数时为 nil，应答里就不写 id
	id     json.RawMessage
	op     string
	fields map[string]json.RawMessage
}

// errNotObject：帧的内容不是 JSON 对象，这是协议错误，流要关掉。
var errNotObject = errors.New("ble frame is not a JSON object")

// parseCommand 解出一条指令。只有"不是 JSON 对象"算协议错误；
// 缺字段、类型不对、不认识的 op 都由调用方按 bad_request 应答。
func parseCommand(body []byte) (*command, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, errNotObject
	}
	c := &command{fields: fields}
	if raw, ok := fields["id"]; ok && isInteger(raw) {
		c.id = raw
	}
	if raw, ok := fields["op"]; ok {
		_ = json.Unmarshal(raw, &c.op)
	}
	return c, nil
}

func isInteger(raw json.RawMessage) bool {
	_, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return err == nil
}

func isNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// boolean 取一个 bool 字段；缺省时为 def。
func (c *command) boolean(name string, def bool) (bool, *Error) {
	raw, ok := c.fields[name]
	if !ok {
		return def, nil
	}
	var v bool
	if isNull(raw) || json.Unmarshal(raw, &v) != nil {
		return false, Errorf(CodeBadRequest, "%s must be a boolean", name)
	}
	return v, nil
}

// requiredBool 取一个必填的 bool 字段。
func (c *command) requiredBool(name string) (bool, *Error) {
	if _, ok := c.fields[name]; !ok {
		return false, Errorf(CodeBadRequest, "missing %s", name)
	}
	return c.boolean(name, false)
}

// integer 取一个整数字段。present 为 false 表示没有这个字段。
func (c *command) integer(name string) (v int64, present bool, e *Error) {
	raw, ok := c.fields[name]
	if !ok {
		return 0, false, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, true, Errorf(CodeBadRequest, "%s must be an integer", name)
	}
	return v, true, nil
}

// conn 取必填的连接号。
func (c *command) conn() (int, *Error) {
	v, ok, e := c.integer("conn")
	if e != nil {
		return 0, e
	}
	if !ok {
		return 0, Errorf(CodeBadRequest, "missing conn")
	}
	if v <= 0 || v > 1<<31-1 {
		return 0, Errorf(CodeNotConnected, "no connection %d on this stream", v)
	}
	return int(v), nil
}

// handle 取必填的 ATT 句柄（1…0xFFFF）。
func (c *command) handle() (uint16, *Error) {
	v, ok, e := c.integer("handle")
	if e != nil {
		return 0, e
	}
	if !ok {
		return 0, Errorf(CodeBadRequest, "missing handle")
	}
	if v < 1 || v > 0xffff {
		return 0, Errorf(CodeBadRequest, "handle %d is not an ATT handle", v)
	}
	return uint16(v), nil
}

// str 取一个必填的字符串字段。
func (c *command) str(name string) (string, *Error) {
	raw, ok := c.fields[name]
	if !ok {
		return "", Errorf(CodeBadRequest, "missing %s", name)
	}
	var s string
	if isNull(raw) || json.Unmarshal(raw, &s) != nil {
		return "", Errorf(CodeBadRequest, "%s must be a string", name)
	}
	return s, nil
}

// bytes 取一个必填的十六进制字段（大小写都接受）。
func (c *command) bytes(name string) ([]byte, *Error) {
	s, e := c.str(name)
	if e != nil {
		return nil, e
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, Errorf(CodeBadRequest, "%s must be a hexadecimal string", name)
	}
	return b, nil
}

// address 取必填的蓝牙地址，写成大写、冒号分隔的形式。
func (c *command) address() (string, *Error) {
	s, e := c.str("address")
	if e != nil {
		return "", e
	}
	addr, ok := normalizeAddress(s)
	if !ok {
		return "", Errorf(CodeBadRequest, "address %q is not AA:BB:CC:DD:EE:FF", s)
	}
	return addr, nil
}

// addressType 取必填的地址类型：public 或 random。
func (c *command) addressType() (string, *Error) {
	s, e := c.str("addressType")
	if e != nil {
		return "", e
	}
	if s != AddressPublic && s != AddressRandom {
		return "", Errorf(CodeBadRequest, "addressType must be %q or %q", AddressPublic, AddressRandom)
	}
	return s, nil
}

// 地址类型（§6.6）。
const (
	AddressPublic = "public"
	AddressRandom = "random"
)

// normalizeAddress 检查 AA:BB:CC:DD:EE:FF 的格式（大小写都接受），返回大写的写法。
func normalizeAddress(s string) (string, bool) {
	if len(s) != 17 {
		return "", false
	}
	for i := 0; i < 17; i++ {
		c := s[i]
		if i%3 == 2 {
			if c != ':' {
				return "", false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
			return "", false
		}
	}
	return strings.ToUpper(s), true
}

// baseUUIDSuffix 是蓝牙基础 UUID 在 16 位 / 32 位部分之后的内容。
const baseUUIDSuffix = "-0000-1000-8000-00805f9b34fb"

// normalizeUUID 把 UUID 写成小写的 128 位带连字符形式；16 位与 32 位的先按蓝牙基础 UUID 展开。
// 不认识的写法原样转小写返回。
func normalizeUUID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "0x")
	switch len(s) {
	case 4:
		return "0000" + s + baseUUIDSuffix
	case 8:
		return s + baseUUIDSuffix
	}
	return s
}
