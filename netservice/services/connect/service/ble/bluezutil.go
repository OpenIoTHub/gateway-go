package ble

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// 本文件是 BlueZ 后端里与 D-Bus 无关的换算，放在没有构建标签的文件里，在任何平台上都能测试。

var attErrorPattern = regexp.MustCompile(`ATT error: 0x([0-9a-fA-F]{1,2})`)

// mapBlueZError 把 BlueZ 的 D-Bus 错误归到协议的错误代码。ATT 错误的写法见 BlueZ
// src/gatt-client.c 的 create_gatt_dbus_error：常见的几个换成了专门的错误名，其余写成
// "Operation failed with ATT error: 0x%02x"。
func mapBlueZError(name, message string) *Error {
	text := strings.TrimPrefix(name, "org.bluez.Error.")
	if message != "" {
		text += ": " + message
	}
	switch name {
	case "org.bluez.Error.NotConnected", "org.freedesktop.DBus.Error.UnknownObject":
		return &Error{Code: CodeNotConnected, Message: text}
	case "org.freedesktop.DBus.Error.NoReply", "org.freedesktop.DBus.Error.Timeout", "org.freedesktop.DBus.Error.TimedOut":
		return &Error{Code: CodeTimeout, Message: text}
	case "org.bluez.Error.InProgress":
		return &Error{Code: CodeBusy, Message: text}
	case "org.bluez.Error.NotPermitted":
		switch message {
		case "Read not permitted":
			return ATTError(attReadNotPermitted, text)
		case "Write not permitted":
			return ATTError(attWriteNotPermitted, text)
		case "Not paired":
			return ATTError(attInsufficientAuthen, text)
		}
	case "org.bluez.Error.NotAuthorized":
		return ATTError(attInsufficientAuthor, text)
	case "org.bluez.Error.InvalidOffset":
		return ATTError(attInvalidOffset, text)
	case "org.bluez.Error.InvalidValueLength":
		return ATTError(attInvalidValueLength, text)
	case "org.bluez.Error.InvalidArguments":
		switch message {
		case "Invalid offset":
			return ATTError(attInvalidOffset, text)
		case "Invalid Length":
			return ATTError(attInvalidValueLength, text)
		}
	case "org.bluez.Error.NotSupported":
		return ATTError(attRequestNotSupport, text)
	case "org.bluez.Error.Failed":
		if m := attErrorPattern.FindStringSubmatch(message); m != nil {
			code, _ := strconv.ParseUint(m[1], 16, 8)
			return ATTError(int(code), text)
		}
		if strings.EqualFold(message, "Not connected") {
			return &Error{Code: CodeNotConnected, Message: text}
		}
	}
	return &Error{Code: CodeFailed, Message: text}
}

// disconnectReason 把 BlueZ Device1.Disconnected 信号的原因换成 HCI 断开原因。
// BlueZ 只给出内核 mgmt 层的六种原因，这里取各自最常见的 HCI 错误码；不知道时为 0。
func disconnectReason(name string) int {
	switch name {
	case "org.bluez.Reason.Timeout":
		return 0x08 // Connection Timeout
	case "org.bluez.Reason.Local", "org.bluez.Reason.Suspend":
		return 0x16 // Connection Terminated by Local Host
	case "org.bluez.Reason.Remote":
		return 0x13 // Remote User Terminated Connection
	case "org.bluez.Reason.Authentication":
		return 0x05 // Authentication Failure
	}
	return 0
}

// gattProperties 把 BlueZ 的 GattCharacteristic1.Flags 换成协议的 properties 取值。
// 只是安全要求的（encrypt-read 等）与服务器端的标志不列出。
func gattProperties(flags []string) []string {
	props := []string{}
	extended := false
	for _, f := range flags {
		switch f {
		case "broadcast", "read", "write", "notify", "indicate":
			props = append(props, f)
		case "write-without-response":
			props = append(props, "writeWithoutResponse")
		case "authenticated-signed-writes":
			props = append(props, "authenticatedSignedWrites")
		case "extended-properties", "reliable-write", "writable-auxiliaries":
			extended = true
		}
	}
	if extended {
		props = append(props, "extendedProperties")
	}
	return props
}

func hasFlag(flags []string, flag string) bool {
	for _, f := range flags {
		if f == flag {
			return true
		}
	}
	return false
}

// handleFromPath 从 BlueZ 的 GATT 对象路径里取句柄：…/service000c、…/char000d、…/desc000f
// 末尾的四位十六进制。BlueZ 的特征路径用的是特征声明的句柄，特征值在它后面一个。
func handleFromPath(objectPath, kind string) (uint16, bool) {
	base := path.Base(objectPath)
	if !strings.HasPrefix(base, kind) || len(base) != len(kind)+4 {
		return 0, false
	}
	v, err := strconv.ParseUint(base[len(kind):], 16, 16)
	if err != nil || v == 0 {
		return 0, false
	}
	return uint16(v), true
}

// devicePath 是 BlueZ 里一个设备的对象路径：/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF。
func devicePath(adapter, address string) string {
	return adapter + "/dev_" + strings.ReplaceAll(address, ":", "_")
}

// adapterIndex 从 /org/bluez/hci0 这样的路径取控制器序号；取不到时为 -1。
func adapterIndex(adapter string) int {
	base := path.Base(adapter)
	if !strings.HasPrefix(base, "hci") {
		return -1
	}
	n, err := strconv.Atoi(base[3:])
	if err != nil || n < 0 || n >= mgmtIndexNone {
		return -1
	}
	return n
}

// cccdUUID 是客户端特征配置描述符。BlueZ 不让客户端直接写它，订阅要走 StartNotify / AcquireNotify。
const cccdUUID = "00002902" + baseUUIDSuffix
