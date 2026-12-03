package accesslog

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRecordKeepsNewestWithinCapacity(t *testing.T) {
	l := New(3)
	for i := 0; i < 10; i++ {
		l.Record(TypeTCP, fmt.Sprintf("10.0.0.%d:80", i), "")
	}
	got := l.Snapshot(0)
	if len(got) != 3 || cap(l.entries) > 4 {
		t.Fatalf("保留了 %d 条（底层容量 %d），应当只有 3 条", len(got), cap(l.entries))
	}
	for i, want := range []string{"10.0.0.9:80", "10.0.0.8:80", "10.0.0.7:80"} {
		if got[i].Target != want {
			t.Fatalf("第 %d 条是 %q，应当是 %q", i, got[i].Target, want)
		}
	}
	if one := l.Snapshot(1); len(one) != 1 || one[0].Target != "10.0.0.9:80" {
		t.Fatalf("limit=1 得到 %+v", one)
	}
	if all := l.Snapshot(99); len(all) != 3 {
		t.Fatalf("limit 超过条数时应当返回全部，得到 %d 条", len(all))
	}
}

func TestConsecutiveIdenticalRequestsMerge(t *testing.T) {
	l := New(4)
	clock := time.Unix(1000, 0)
	l.now = func() time.Time { return clock }
	l.Record(TypeTCP, "a:1", "refused")
	clock = time.Unix(2000, 0)
	l.Record(TypeTCP, "a:1", "timeout")
	l.Record(TypeTCP, "a:1", "") // 结果不同：新的一条
	l.Record(TypeUDP, "a:1", "")
	got := l.Snapshot(0)
	if len(got) != 3 {
		t.Fatalf("得到 %d 条：%+v", len(got), got)
	}
	failed := got[2]
	if failed.Count != 2 || failed.Time != 2000 || failed.Error != "timeout" || failed.OK {
		t.Fatalf("合并后的记录不对：%+v", failed)
	}
	if !got[1].OK || got[1].Count != 1 || got[0].Type != TypeUDP {
		t.Fatalf("后两条不对：%+v", got[:2])
	}
	// 写满并绕回之后仍然只和最新的一条合并
	for i := 0; i < 6; i++ {
		l.Record(TypeService, "mDNSFind", "")
	}
	got = l.Snapshot(0)
	if len(got) != 4 || got[0].Count != 6 || got[1].Type != TypeUDP {
		t.Fatalf("绕回后的记录不对：%+v", got)
	}
}

func TestStringsAreTruncatedAtRuneBoundary(t *testing.T) {
	l := New(1)
	l.Record(TypeWs, strings.Repeat("目", 200), strings.Repeat("错", 100))
	e := l.Snapshot(0)[0]
	if len(e.Target) > MaxTarget || len(e.Error) > MaxError {
		t.Fatalf("没有截断：%d / %d 字节", len(e.Target), len(e.Error))
	}
	if !utf8.ValidString(e.Target) || !utf8.ValidString(e.Error) {
		t.Fatal("截断切坏了 UTF-8 字符")
	}
	if len(e.Target) != MaxTarget/3*3 {
		t.Fatalf("target 留下 %d 字节", len(e.Target))
	}
}

func TestZeroCapacityRecordsNothing(t *testing.T) {
	l := New(0)
	l.Record(TypeTCP, "a:1", "")
	if got := l.Snapshot(0); len(got) != 0 {
		t.Fatalf("得到 %+v", got)
	}
}

func TestConcurrentUse(t *testing.T) {
	l := New(16)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				l.Record(TypeTCP, fmt.Sprintf("h%d:%d", g, i%3), "")
				_ = l.Snapshot(5)
			}
		}(g)
	}
	wg.Wait()
	if n := len(l.Snapshot(0)); n != 16 {
		t.Fatalf("保留了 %d 条", n)
	}
}

func TestTargets(t *testing.T) {
	if got := HostPort("fe80::1", 22); got != "[fe80::1]:22" {
		t.Fatal(got)
	}
	if got := HostPort("192.168.1.1", 80); got != "192.168.1.1:80" {
		t.Fatal(got)
	}
	for raw, want := range map[string]string{
		"ws://user:secret@192.168.1.2:8080/ws?token=abc#frag": "ws://192.168.1.2:8080/ws",
		"wss://example.com/path":                              "wss://example.com/path",
		"ws://[fe80::1]:81/x?y=1":                             "ws://[fe80::1]:81/x",
		"ws://user:secret@bad host/x?token=abc":               "ws://bad host/x",
		"user:secret@host/x?token=abc":                        "host/x",
	} {
		if got := URL(raw); got != want {
			t.Errorf("URL(%q) = %q，应当是 %q", raw, got, want)
		}
	}
}
