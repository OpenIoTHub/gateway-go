package ble

import (
	"reflect"
	"testing"
)

func TestMapBlueZError(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		code          string
		att           int
	}{
		{"org.bluez.Error.NotPermitted", "Read not permitted", CodeGATT, attReadNotPermitted},
		{"org.bluez.Error.NotPermitted", "Write not permitted", CodeGATT, attWriteNotPermitted},
		{"org.bluez.Error.NotPermitted", "Not paired", CodeGATT, attInsufficientAuthen},
		{"org.bluez.Error.NotPermitted", "Notify acquired", CodeFailed, 0},
		{"org.bluez.Error.NotAuthorized", "Not Authorized", CodeGATT, attInsufficientAuthor},
		{"org.bluez.Error.InvalidArguments", "Invalid offset", CodeGATT, attInvalidOffset},
		{"org.bluez.Error.InvalidArguments", "Invalid Length", CodeGATT, attInvalidValueLength},
		{"org.bluez.Error.InvalidArguments", "Invalid arguments in method call", CodeFailed, 0},
		{"org.bluez.Error.NotSupported", "Operation is not supported", CodeGATT, attRequestNotSupport},
		{"org.bluez.Error.Failed", "Operation failed with ATT error: 0x0e", CodeGATT, 0x0e},
		{"org.bluez.Error.Failed", "Operation failed with ATT error: 0x80", CodeGATT, 0x80},
		{"org.bluez.Error.Failed", "Not connected", CodeNotConnected, 0},
		{"org.bluez.Error.Failed", "le-connection-abort-by-local", CodeFailed, 0},
		{"org.bluez.Error.NotConnected", "Not Connected", CodeNotConnected, 0},
		{"org.freedesktop.DBus.Error.UnknownObject", "Method \"ReadValue\" doesn't exist", CodeNotConnected, 0},
		{"org.freedesktop.DBus.Error.NoReply", "Did not receive a reply", CodeTimeout, 0},
		{"org.bluez.Error.InProgress", "In Progress", CodeBusy, 0},
		{"org.bluez.Error.Something", "", CodeFailed, 0},
	} {
		e := mapBlueZError(tc.name, tc.message)
		if e.Code != tc.code || e.ATT != tc.att || e.Message == "" {
			t.Errorf("mapBlueZError(%s, %q) = %+v, 期望 %s/%d", tc.name, tc.message, e, tc.code, tc.att)
		}
	}
}

func TestDisconnectReason(t *testing.T) {
	for name, want := range map[string]int{
		"org.bluez.Reason.Timeout":        0x08,
		"org.bluez.Reason.Local":          0x16,
		"org.bluez.Reason.Remote":         0x13,
		"org.bluez.Reason.Authentication": 0x05,
		"org.bluez.Reason.Suspend":        0x16,
		"org.bluez.Reason.Unknown":        0,
		"":                                0,
	} {
		if got := disconnectReason(name); got != want {
			t.Errorf("disconnectReason(%q) = %#x", name, got)
		}
	}
}

func TestGATTProperties(t *testing.T) {
	got := gattProperties([]string{"read", "write-without-response", "write", "notify", "indicate", "broadcast",
		"authenticated-signed-writes", "reliable-write", "encrypt-read", "secure-write"})
	want := []string{"read", "writeWithoutResponse", "write", "notify", "indicate", "broadcast", "authenticatedSignedWrites", "extendedProperties"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gattProperties = %v", got)
	}
	if got := gattProperties(nil); got == nil || len(got) != 0 {
		t.Fatalf("没有标志时应当是空数组: %#v", got)
	}
}

func TestBlueZPaths(t *testing.T) {
	for _, tc := range []struct {
		path, kind string
		handle     uint16
		ok         bool
	}{
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/service000c", "service", 0x0c, true},
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/service000c/char000d", "char", 0x0d, true},
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/service000c/char000d/desc000f", "desc", 0x0f, true},
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/service000c/char000d", "desc", 0, false},
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/service0000", "service", 0, false},
		{"/org/bluez/hci0/dev_A4_C1_38_00_11_22/char00zz", "char", 0, false},
	} {
		h, ok := handleFromPath(tc.path, tc.kind)
		if h != tc.handle || ok != tc.ok {
			t.Errorf("handleFromPath(%s, %s) = %#x %v", tc.path, tc.kind, h, ok)
		}
	}
	if got := devicePath("/org/bluez/hci1", "A4:C1:38:00:11:22"); got != "/org/bluez/hci1/dev_A4_C1_38_00_11_22" {
		t.Fatal(got)
	}
	for p, want := range map[string]int{"/org/bluez/hci0": 0, "/org/bluez/hci12": 12, "/org/bluez/foo": -1, "/org/bluez/hcix": -1} {
		if got := adapterIndex(p); got != want {
			t.Errorf("adapterIndex(%s) = %d", p, got)
		}
	}
}
