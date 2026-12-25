// Package files 实现扩展能力 files：把网关所在主机上的一个目录共享给访问端（PROTOCOL.md §6.2）。
//
// 本包不依赖网关的其他部分，裁掉它只需要不编译登记它的那个文件（build tag nofiles）。
package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

// 应答里的 Code（协议的一部分）
const (
	CodeFailed    = 1 // 请求有误或操作失败
	CodeNotFound  = 2 // 路径不存在
	CodeForbidden = 3 // 只读共享、越出共享目录、系统权限不足
	CodeExists    = 4 // 目标已存在
)

// tempSuffix 是上传过程中临时文件的后缀；列目录时不显示这些文件。
const tempSuffix = ".oihpart"

// Share 是一个共享目录。
type Share struct {
	Root     string
	ReadOnly bool
}

// Request 是 NewService.Config 里的请求。
type Request struct {
	Op        string `json:"op"`
	Path      string `json:"path"`
	To        string `json:"to"`
	Recursive bool   `json:"recursive"`
	Overwrite bool   `json:"overwrite"`
	Offset    int64  `json:"offset"`
	Length    int64  `json:"length"`
	Size      int64  `json:"size"`
}

// Entry 是一个文件或目录。
type Entry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

type opError struct {
	code int
	text string
}

func (e *opError) Error() string { return e.text }

func failf(code int, format string, a ...interface{}) *opError {
	return &opError{code: code, text: fmt.Sprintf(format, a...)}
}

// asOpError 把系统错误归到协议的错误码上。应答里只带原因，不带主机上的真实路径。
func asOpError(err error) *opError {
	var oe *opError
	if errors.As(err, &oe) {
		return oe
	}
	reason := err.Error()
	var pe *fs.PathError
	var le *os.LinkError
	if errors.As(err, &pe) {
		reason = pe.Err.Error()
	} else if errors.As(err, &le) {
		reason = le.Err.Error()
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &opError{CodeNotFound, reason}
	case errors.Is(err, fs.ErrPermission):
		return &opError{CodeForbidden, reason}
	case errors.Is(err, fs.ErrExist):
		return &opError{CodeExists, reason}
	}
	return &opError{CodeFailed, reason}
}

// Serve 处理流上的一个 files 请求，结束时关闭流。
func (s *Share) Serve(stream net.Conn, config string) error {
	defer stream.Close()
	var req Request
	if err := json.Unmarshal([]byte(config), &req); err != nil {
		return reply(stream, nil, failf(CodeFailed, "bad request: %v", err))
	}
	switch req.Op {
	case "list":
		result, err := s.list(req.Path)
		return reply(stream, result, err)
	case "stat":
		result, err := s.stat(req.Path)
		return reply(stream, result, err)
	case "mkdir":
		return reply(stream, struct{}{}, s.mkdir(req.Path))
	case "remove":
		return reply(stream, struct{}{}, s.remove(req.Path, req.Recursive))
	case "rename":
		return reply(stream, struct{}{}, s.rename(req.Path, req.To, req.Overwrite))
	case "read":
		return s.read(stream, &req)
	case "write":
		return s.write(stream, &req)
	default:
		return reply(stream, nil, failf(CodeFailed, "unknown op %q", req.Op))
	}
}

func reply(stream net.Conn, result interface{}, err error) error {
	if err != nil {
		oe := asOpError(err)
		return msg.WriteMsg(stream, &models.JsonResponse{Code: oe.code, Msg: "Failed", Result: oe.text})
	}
	body, err := json.Marshal(result)
	if err != nil {
		return msg.WriteMsg(stream, &models.JsonResponse{Code: CodeFailed, Msg: "Failed", Result: err.Error()})
	}
	return msg.WriteMsg(stream, &models.JsonResponse{Code: 0, Msg: "Success", Result: string(body)})
}

// resolve 把访问端给的虚拟路径变成主机上的真实路径。
// 返回规整后的虚拟路径（以 / 开头）和解析完符号链接的真实路径；真实路径不在共享目录里时拒绝。
func (s *Share) resolve(p string) (virtual, real string, err error) {
	if strings.ContainsRune(p, 0) {
		return "", "", failf(CodeFailed, "invalid path")
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(p, `\:`) {
		// 反斜杠是分隔符、冒号能指到别的盘符或数据流，都会让"一个路径分量"越出共享目录
		return "", "", failf(CodeFailed, "invalid path")
	}
	virtual = path.Clean("/" + p)
	root, err := filepath.EvalSymlinks(s.Root)
	if err != nil {
		return "", "", failf(CodeFailed, "shared directory is not available")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", "", failf(CodeFailed, "shared directory is not available")
	}
	real, err = evalExisting(filepath.Join(root, filepath.FromSlash(virtual)))
	if err != nil {
		return "", "", asOpError(err)
	}
	if real != root && !strings.HasPrefix(real, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)) {
		return "", "", failf(CodeForbidden, "path is outside the shared directory")
	}
	return virtual, real, nil
}

// evalExisting 解析路径里的符号链接；路径末尾还不存在的部分原样保留
// （新建文件、新建目录时目标本来就不存在，要看的是它的上级目录最终落在哪里）。
func evalExisting(full string) (string, error) {
	real, err := filepath.EvalSymlinks(full)
	if err == nil {
		return real, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(full)
	if parent == full {
		return "", err
	}
	realParent, err := evalExisting(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(realParent, filepath.Base(full)), nil
}

func entryOf(name string, info fs.FileInfo) Entry {
	e := Entry{Name: name, Dir: info.IsDir(), Mtime: info.ModTime().Unix()}
	if !e.Dir {
		e.Size = info.Size()
	}
	return e
}

type listResult struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
}

func (s *Share) list(p string) (*listResult, error) {
	virtual, real, err := s.resolve(p)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	rootReal, err := filepath.EvalSymlinks(s.Root)
	if err == nil {
		rootReal, _ = filepath.Abs(rootReal)
	}
	rootPrefix := strings.TrimSuffix(rootReal, string(filepath.Separator)) + string(filepath.Separator)
	result := &listResult{Path: virtual, Entries: make([]Entry, 0, len(items))}
	for _, item := range items {
		name := item.Name()
		if strings.HasSuffix(name, tempSuffix) {
			continue
		}
		full := filepath.Join(real, name)
		if item.Type()&fs.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(full)
			if rerr == nil {
				resolved, _ = filepath.Abs(resolved)
			}
			if rerr != nil || (rootReal != "" && resolved != rootReal && !strings.HasPrefix(resolved, rootPrefix)) {
				linfo, lerr := item.Info()
				if lerr != nil {
					continue
				}
				result.Entries = append(result.Entries, Entry{Name: name, Dir: false, Size: 0, Mtime: linfo.ModTime().Unix()})
				continue
			}
		}
		// 符号链接在共享目录内时按它指向的东西显示；指向的东西不存在时按链接本身显示
		info, err := os.Stat(full)
		if err != nil {
			if info, err = item.Info(); err != nil {
				continue
			}
		}
		result.Entries = append(result.Entries, entryOf(name, info))
	}
	return result, nil
}

func (s *Share) stat(p string) (*Entry, error) {
	virtual, real, err := s.resolve(p)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	name := ""
	if virtual != "/" {
		name = path.Base(virtual)
	}
	e := entryOf(name, info)
	return &e, nil
}

func (s *Share) writable() error {
	if s.ReadOnly {
		return failf(CodeForbidden, "the shared directory is read-only")
	}
	return nil
}

func (s *Share) mkdir(p string) error {
	if err := s.writable(); err != nil {
		return err
	}
	_, real, err := s.resolve(p)
	if err != nil {
		return err
	}
	if info, err := os.Stat(real); err == nil && !info.IsDir() {
		return failf(CodeExists, "a file with this name already exists")
	}
	return os.MkdirAll(real, 0755)
}

func (s *Share) remove(p string, recursive bool) error {
	if err := s.writable(); err != nil {
		return err
	}
	virtual, real, err := s.resolve(p)
	if err != nil {
		return err
	}
	if virtual == "/" {
		return failf(CodeForbidden, "the shared directory itself cannot be removed")
	}
	if _, err := os.Lstat(real); err != nil {
		return err
	}
	if recursive {
		return os.RemoveAll(real)
	}
	err = os.Remove(real)
	if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist) {
		return failf(CodeFailed, "directory is not empty")
	}
	return err
}

func (s *Share) rename(from, to string, overwrite bool) error {
	if err := s.writable(); err != nil {
		return err
	}
	virtualFrom, realFrom, err := s.resolve(from)
	if err != nil {
		return err
	}
	virtualTo, realTo, err := s.resolve(to)
	if err != nil {
		return err
	}
	if virtualFrom == "/" || virtualTo == "/" {
		return failf(CodeForbidden, "the shared directory itself cannot be renamed")
	}
	if _, err := os.Lstat(realFrom); err != nil {
		return err
	}
	if realFrom == realTo {
		return nil
	}
	if _, err := os.Lstat(realTo); err == nil && !overwrite {
		return failf(CodeExists, "target already exists")
	}
	return os.Rename(realFrom, realTo)
}

type readResult struct {
	Size   int64 `json:"size"`
	Offset int64 `json:"offset"`
	Length int64 `json:"length"`
}

// read 应答之后在同一条流上发送恰好 Length 字节的内容。
func (s *Share) read(stream net.Conn, req *Request) error {
	_, real, err := s.resolve(req.Path)
	if err != nil {
		return reply(stream, nil, err)
	}
	if req.Offset < 0 || req.Length < 0 {
		return reply(stream, nil, failf(CodeFailed, "invalid range"))
	}
	f, err := os.Open(real)
	if err != nil {
		return reply(stream, nil, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return reply(stream, nil, err)
	}
	if info.IsDir() {
		return reply(stream, nil, failf(CodeFailed, "is a directory"))
	}
	result := readResult{Size: info.Size(), Offset: req.Offset}
	if req.Offset < info.Size() {
		result.Length = info.Size() - req.Offset
		if req.Length > 0 && req.Length < result.Length {
			result.Length = req.Length
		}
	}
	if result.Length > 0 {
		if _, err := f.Seek(req.Offset, io.SeekStart); err != nil {
			return reply(stream, nil, err)
		}
	}
	if err := reply(stream, result, nil); err != nil {
		return err
	}
	_, err = io.CopyN(stream, f, result.Length)
	return err
}

// write 先应答"可以开始"，收齐 Size 字节后才把文件放到目标位置，再应答结果。
func (s *Share) write(stream net.Conn, req *Request) error {
	entry, tmp, err := s.beginWrite(req)
	if err != nil {
		return reply(stream, nil, err)
	}
	real := entry.real
	done := false
	defer func() {
		if !done {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := reply(stream, struct{}{}, nil); err != nil {
		return err
	}
	if _, err := io.CopyN(tmp, stream, req.Size); err != nil {
		// 访问端中途断开，或者磁盘写不下去了
		_ = reply(stream, nil, failf(CodeFailed, "upload interrupted: %v", asOpError(err).text))
		return err
	}
	if err := tmp.Close(); err != nil {
		return reply(stream, nil, err)
	}
	if err := os.Rename(tmp.Name(), real); err != nil {
		return reply(stream, nil, err)
	}
	done = true
	info, err := os.Stat(real)
	if err != nil {
		return reply(stream, nil, err)
	}
	return reply(stream, entryOf(entry.name, info), nil)
}

type writeTarget struct {
	real string
	name string
}

func (s *Share) beginWrite(req *Request) (*writeTarget, *os.File, error) {
	if err := s.writable(); err != nil {
		return nil, nil, err
	}
	if req.Size < 0 {
		return nil, nil, failf(CodeFailed, "invalid size")
	}
	virtual, real, err := s.resolve(req.Path)
	if err != nil {
		return nil, nil, err
	}
	if virtual == "/" {
		return nil, nil, failf(CodeFailed, "is a directory")
	}
	if info, err := os.Stat(real); err == nil {
		if info.IsDir() {
			return nil, nil, failf(CodeFailed, "is a directory")
		}
		if !req.Overwrite {
			return nil, nil, failf(CodeExists, "target already exists")
		}
	}
	name := path.Base(virtual)
	tmp, err := os.CreateTemp(filepath.Dir(real), "."+name+".*"+tempSuffix)
	if err != nil {
		return nil, nil, err
	}
	// CreateTemp 建出来的是 0600，上传的文件按普通文件的权限
	_ = tmp.Chmod(0644)
	return &writeTarget{real: real, name: name}, tmp, nil
}
