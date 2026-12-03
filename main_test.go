package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/info"
)

// captureStdout 运行 fn 并返回它写到标准输出的内容。
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	done := make(chan string)
	go func() {
		out, _ := io.ReadAll(r)
		done <- string(out)
	}()
	fn()
	w.Close()
	return <-done
}

// Homebrew formula 的测试：
//
//	assert_match version.to_s, shell_output("#{bin}/gateway-go -v 2>&1")
//	assert_match "config created", shell_output("#{bin}/gateway-go init --config=gateway.yml 2>&1")
//	assert_path_exists testpath/"gateway.yml"
//
// 版本号由 -X .../info.Version 注入。这两条命令的行为变了，新版本就进不了 homebrew-core。
func TestHomebrewFormulaContract(t *testing.T) {
	origVersion, origPath := info.Version, config.ConfigFilePath
	t.Cleanup(func() {
		info.Version = origVersion
		config.ConfigFilePath = origPath
	})

	t.Run("version", func(t *testing.T) {
		info.Version = "9.8.7"
		app := newApp()
		var out bytes.Buffer
		app.Writer = &out
		if err := app.Run([]string{"gateway-go", "-v"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "9.8.7") {
			t.Fatalf("-v 的输出里没有版本号: %q", out.String())
		}
	})

	t.Run("init", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "gateway.yml")
		var runErr error
		out := captureStdout(t, func() {
			runErr = newApp().Run([]string{"gateway-go", "init", "--config=" + path})
		})
		if runErr != nil {
			t.Fatal(runErr)
		}
		if !strings.Contains(out, "config created") {
			t.Fatalf("init 的输出里没有 \"config created\": %q", out)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("init 没有生成配置文件: %v", err)
		}
	})

	t.Run("init fails loudly", func(t *testing.T) {
		// 目标路径的上级是个普通文件，目录建不出来
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, nil, 0644); err != nil {
			t.Fatal(err)
		}
		var runErr error
		captureStdout(t, func() {
			runErr = newApp().Run([]string{"gateway-go", "init", "--config=" + filepath.Join(blocker, "gateway.yml")})
		})
		if runErr == nil {
			t.Fatal("配置文件写不出去时 init 应当返回错误")
		}
	})
}

// 旧的构建脚本注入 main.version：登录报文、mDNS 里上报的版本号（info.Version）也要跟着变。
func TestLegacyMainVersionInjection(t *testing.T) {
	orig := info.Version
	t.Cleanup(func() { info.Version = orig })
	info.Version = ""
	info.Adopt("1.2.3", "", "", "")
	if info.Version != "1.2.3" {
		t.Fatalf("info.Version = %q", info.Version)
	}
	// 没有注入时不覆盖已有的值
	info.Adopt("", "", "", "")
	if info.Version != "1.2.3" {
		t.Fatalf("空值覆盖了 info.Version: %q", info.Version)
	}
}
