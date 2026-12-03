package files

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

func newShare(t *testing.T) *Share {
	t.Helper()
	return &Share{Root: t.TempDir()}
}

// call 发起一个请求，返回访问端这一侧的连接和第一条应答。
func call(t *testing.T, s *Share, req Request) (net.Conn, *models.JsonResponse) {
	t.Helper()
	config, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	local, remote := net.Pipe()
	t.Cleanup(func() { local.Close() })
	go s.Serve(remote, string(config))
	_ = local.SetDeadline(time.Now().Add(10 * time.Second))
	return local, readReply(t, local)
}

func readReply(t *testing.T, c net.Conn) *models.JsonResponse {
	t.Helper()
	m, err := msg.ReadMsg(c)
	if err != nil {
		t.Fatalf("读应答: %v", err)
	}
	r, ok := m.(*models.JsonResponse)
	if !ok {
		t.Fatalf("期望 JsonResponse，得到 %T", m)
	}
	return r
}

func wantCode(t *testing.T, r *models.JsonResponse, code int) {
	t.Helper()
	if r.Code != code {
		t.Fatalf("Code = %d（%s），期望 %d", r.Code, r.Result, code)
	}
	if code == 0 && r.Msg != "Success" || code != 0 && r.Msg != "Failed" {
		t.Fatalf("Code %d 的 Msg = %q", r.Code, r.Msg)
	}
}

func upload(t *testing.T, s *Share, p string, data []byte, overwrite bool) *models.JsonResponse {
	t.Helper()
	c, r := call(t, s, Request{Op: "write", Path: p, Size: int64(len(data)), Overwrite: overwrite})
	if r.Code != 0 {
		return r
	}
	// net.Pipe 上零字节的写也要等对端来读，空文件就不写了
	if len(data) > 0 {
		if _, err := c.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	return readReply(t, c)
}

func download(t *testing.T, s *Share, req Request) (readResult, []byte) {
	t.Helper()
	req.Op = "read"
	c, r := call(t, s, req)
	wantCode(t, r, 0)
	var head readResult
	if err := json.Unmarshal([]byte(r.Result), &head); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return head, data
}

func TestWriteThenReadRoundTrip(t *testing.T) {
	s := newShare(t)
	data := make([]byte, 3<<20+17)
	rand.Read(data)

	r := upload(t, s, "/dir/../big.bin", data, false)
	wantCode(t, r, 0)
	var e Entry
	if err := json.Unmarshal([]byte(r.Result), &e); err != nil {
		t.Fatal(err)
	}
	if e.Name != "big.bin" || e.Dir || e.Size != int64(len(data)) || e.Mtime == 0 {
		t.Fatalf("entry = %+v", e)
	}

	head, got := download(t, s, Request{Path: "big.bin"})
	if head.Size != int64(len(data)) || head.Offset != 0 || head.Length != int64(len(data)) {
		t.Fatalf("head = %+v", head)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("下载的内容和上传的不一样")
	}

	head, got = download(t, s, Request{Path: "/big.bin", Offset: 100, Length: 50})
	if head.Length != 50 || !bytes.Equal(got, data[100:150]) {
		t.Fatalf("区间读取不对: head=%+v len=%d", head, len(got))
	}
	head, got = download(t, s, Request{Path: "/big.bin", Offset: int64(len(data)) + 5})
	if head.Length != 0 || len(got) != 0 {
		t.Fatalf("越过文件末尾应当读到 0 字节: head=%+v len=%d", head, len(got))
	}
}

func TestWriteDoesNotOverwriteUnlessAsked(t *testing.T) {
	s := newShare(t)
	wantCode(t, upload(t, s, "a.txt", []byte("one"), false), 0)
	wantCode(t, upload(t, s, "a.txt", []byte("two"), false), CodeExists)
	wantCode(t, upload(t, s, "a.txt", []byte("three"), true), 0)
	if got, _ := os.ReadFile(filepath.Join(s.Root, "a.txt")); string(got) != "three" {
		t.Fatalf("内容 = %q", got)
	}
	wantCode(t, upload(t, s, "empty", nil, false), 0)
	wantCode(t, upload(t, s, "missing-dir/a.txt", []byte("x"), false), CodeNotFound)
}

// 上传到一半断开：既没有目标文件，也不留下临时文件。
func TestInterruptedWriteLeavesNothing(t *testing.T) {
	s := newShare(t)
	c, r := call(t, s, Request{Op: "write", Path: "half.bin", Size: 1000})
	wantCode(t, r, 0)
	c.Write(make([]byte, 100))
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		items, _ := os.ReadDir(s.Root)
		if len(items) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("目录里还留着 %v", items[0].Name())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestListStatMkdirRenameRemove(t *testing.T) {
	s := newShare(t)
	_, r := call(t, s, Request{Op: "mkdir", Path: "/docs/sub"})
	wantCode(t, r, 0)
	_, r = call(t, s, Request{Op: "mkdir", Path: "/docs/sub"})
	wantCode(t, r, 0)
	wantCode(t, upload(t, s, "/docs/a.txt", []byte("hello"), false), 0)
	_, r = call(t, s, Request{Op: "mkdir", Path: "/docs/a.txt"})
	wantCode(t, r, CodeExists)

	_, r = call(t, s, Request{Op: "list", Path: "docs/"})
	wantCode(t, r, 0)
	var listed listResult
	if err := json.Unmarshal([]byte(r.Result), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Path != "/docs" || len(listed.Entries) != 2 {
		t.Fatalf("list = %+v", listed)
	}
	byName := map[string]Entry{}
	for _, e := range listed.Entries {
		byName[e.Name] = e
	}
	if !byName["sub"].Dir || byName["a.txt"].Dir || byName["a.txt"].Size != 5 {
		t.Fatalf("list = %+v", listed)
	}

	_, r = call(t, s, Request{Op: "stat", Path: ""})
	wantCode(t, r, 0)
	if !strings.Contains(r.Result, `"name":""`) || !strings.Contains(r.Result, `"dir":true`) {
		t.Fatalf("根目录的 stat = %s", r.Result)
	}
	_, r = call(t, s, Request{Op: "stat", Path: "/nope"})
	wantCode(t, r, CodeNotFound)
	_, r = call(t, s, Request{Op: "list", Path: "/nope"})
	wantCode(t, r, CodeNotFound)

	_, r = call(t, s, Request{Op: "rename", Path: "/docs/a.txt", To: "/docs/sub"})
	wantCode(t, r, CodeExists)
	_, r = call(t, s, Request{Op: "rename", Path: "/docs/a.txt", To: "/docs/sub/b.txt"})
	wantCode(t, r, 0)
	_, r = call(t, s, Request{Op: "rename", Path: "/docs/a.txt", To: "/docs/c.txt"})
	wantCode(t, r, CodeNotFound)

	_, r = call(t, s, Request{Op: "remove", Path: "/docs"})
	wantCode(t, r, CodeFailed)
	_, r = call(t, s, Request{Op: "remove", Path: "/"})
	wantCode(t, r, CodeForbidden)
	_, r = call(t, s, Request{Op: "remove", Path: "/docs", Recursive: true})
	wantCode(t, r, 0)
	_, r = call(t, s, Request{Op: "remove", Path: "/docs"})
	wantCode(t, r, CodeNotFound)

	_, r = call(t, s, Request{Op: "chmod", Path: "/"})
	wantCode(t, r, CodeFailed)
}

// ".." 不能越过共享目录：规整之后落在根上。
func TestDotDotStaysInsideRoot(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret"), []byte("s"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &Share{Root: filepath.Join(parent, "share")}
	if err := os.Mkdir(s.Root, 0755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/../secret", "../secret", "/a/../../secret", "/./../secret"} {
		_, r := call(t, s, Request{Op: "stat", Path: p})
		wantCode(t, r, CodeNotFound)
		_, r = call(t, s, Request{Op: "read", Path: p})
		wantCode(t, r, CodeNotFound)
	}
	wantCode(t, upload(t, s, "/../planted", []byte("x"), false), 0)
	if _, err := os.Stat(filepath.Join(parent, "planted")); err == nil {
		t.Fatal("文件被写到了共享目录外面")
	}
	if _, err := os.Stat(filepath.Join(s.Root, "planted")); err != nil {
		t.Fatal(err)
	}
}

// 共享目录里指向外面的符号链接不能被用来读写外面的文件。
func TestSymlinkEscapeIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("建符号链接需要特权")
	}
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	if err := os.Mkdir(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &Share{Root: filepath.Join(parent, "share")}
	if err := os.Mkdir(s.Root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.Root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(s.Root, "link")); err != nil {
		t.Fatal(err)
	}
	// 指向共享目录里面的链接是允许的
	if err := os.WriteFile(filepath.Join(s.Root, "real"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(s.Root, "inner")); err != nil {
		t.Fatal(err)
	}

	for _, req := range []Request{
		{Op: "list", Path: "/out"},
		{Op: "stat", Path: "/out/secret"},
		{Op: "read", Path: "/out/secret"},
		{Op: "read", Path: "/link"},
		{Op: "write", Path: "/out/new", Size: 1},
		{Op: "write", Path: "/link", Size: 1, Overwrite: true},
		{Op: "mkdir", Path: "/out/dir"},
		{Op: "remove", Path: "/out/secret"},
		{Op: "rename", Path: "/real", To: "/out/moved"},
	} {
		_, r := call(t, s, req)
		if r.Code != CodeForbidden {
			t.Errorf("%s %s: Code = %d（%s），期望 %d", req.Op, req.Path, r.Code, r.Result, CodeForbidden)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "secret")); string(got) != "s" {
		t.Fatal("共享目录外面的文件被改了")
	}
	_, data := download(t, s, Request{Path: "/inner"})
	if string(data) != "ok" {
		t.Fatalf("经内部链接读到 %q", data)
	}
}

func TestReadOnlyShare(t *testing.T) {
	s := newShare(t)
	if err := os.WriteFile(filepath.Join(s.Root, "a.txt"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	s.ReadOnly = true
	for _, req := range []Request{
		{Op: "mkdir", Path: "/d"},
		{Op: "remove", Path: "/a.txt"},
		{Op: "rename", Path: "/a.txt", To: "/b.txt"},
		{Op: "write", Path: "/c.txt", Size: 1},
	} {
		_, r := call(t, s, req)
		if r.Code != CodeForbidden {
			t.Errorf("%s: Code = %d，期望 %d", req.Op, r.Code, CodeForbidden)
		}
	}
	_, data := download(t, s, Request{Path: "/a.txt"})
	if string(data) != "hello" {
		t.Fatalf("只读共享应当可以下载，读到 %q", data)
	}
}

// 应答里不能带主机上的真实路径。
func TestErrorsDoNotLeakHostPaths(t *testing.T) {
	s := newShare(t)
	_, r := call(t, s, Request{Op: "read", Path: "/nope/x"})
	wantCode(t, r, CodeNotFound)
	if strings.Contains(r.Result, s.Root) {
		t.Fatalf("应答里带着真实路径: %s", r.Result)
	}
}

func TestBadRequests(t *testing.T) {
	s := newShare(t)
	local, remote := net.Pipe()
	defer local.Close()
	go s.Serve(remote, "not json")
	_ = local.SetDeadline(time.Now().Add(5 * time.Second))
	wantCode(t, readReply(t, local), CodeFailed)

	_, r := call(t, s, Request{Op: "read", Path: "/"})
	wantCode(t, r, CodeFailed)
	_, r = call(t, s, Request{Op: "write", Path: "/x", Size: -1})
	wantCode(t, r, CodeFailed)
	_, r = call(t, s, Request{Op: "stat", Path: "a\x00b"})
	wantCode(t, r, CodeFailed)
}
