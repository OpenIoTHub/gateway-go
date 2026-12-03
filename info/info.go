// Package info 保存构建信息。
//
// Version、Commit、Date、BuiltBy 由打包方通过 -ldflags "-X" 注入（Homebrew、OpenWrt、goreleaser），
// 所以它们必须保持为不带初始化表达式的包级字符串变量，名字和所在包路径也不能改。
package info

import (
	"fmt"
	"runtime/debug"
)

var (
	Version = ""
	Commit  = ""
	Date    = ""
	BuiltBy = ""
)

// Repository 是项目主页，用于日志和 mDNS 的 TXT 记录。
const Repository = "https://github.com/OpenIoTHub/gateway-go"

func init() {
	fillFromBuildInfo()
}

// modulePath 是本模块的路径，用来在构建信息里认出自己。
const modulePath = "github.com/OpenIoTHub/gateway-go/v2"

// fillFromBuildInfo 在没有注入 ldflags 时用 Go 自带的构建信息补全：
// go install / 本地 go build 时本模块是主模块；被 App 当库引用时（gomobile 等）从依赖列表里找自己的版本。
func fillFromBuildInfo() {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	if bi.Main.Path != modulePath {
		if Version != "" {
			return
		}
		for _, dep := range bi.Deps {
			if dep.Path == modulePath {
				if dep.Replace != nil {
					dep = dep.Replace
				}
				if dep.Version != "" && dep.Version != "(devel)" {
					Version = dep.Version
				}
				return
			}
		}
		return
	}
	if Version == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		Version = bi.Main.Version
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if Commit == "" {
				Commit = s.Value
			}
		case "vcs.time":
			if Date == "" {
				Date = s.Value
			}
		}
	}
}

// Adopt 接收旧式的 -X main.version=... 注入：非空的值覆盖本包里对应的变量，
// 这样登录报文和 mDNS 里上报的版本号与 -v 显示的一致。
func Adopt(version, commit, date, builtBy string) {
	if version != "" {
		Version = version
	}
	if commit != "" {
		Commit = commit
	}
	if date != "" {
		Date = date
	}
	if builtBy != "" {
		BuiltBy = builtBy
	}
}

// BuildVersion 生成 -v 的输出。参数非空时优先于本包变量。
func BuildVersion(version, commit, date, builtBy string) string {
	coalesce := func(input, fallback string) string {
		if input != "" {
			return input
		}
		return fallback
	}
	result := coalesce(version, Version)
	result = fmt.Sprintf("%s\ncommit: %s", result, coalesce(commit, Commit))
	result = fmt.Sprintf("%s\nbuilt at: %s", result, coalesce(date, Date))
	result = fmt.Sprintf("%s\nbuilt by: %s", result, coalesce(builtBy, BuiltBy))
	return result
}

func PrintLogo() {
	fmt.Println("                                                                             ")
	fmt.Println(" ,-----.                       ,--.      ,--------.,--.  ,--.        ,--.    ")
	fmt.Println("'  .-.  ' ,---.  ,---. ,--,--, |  | ,---.'--.  .--'|  '--'  |,--.,--.|  |-.  ")
	fmt.Println("|  | |  || .-. || .-. :|      \\|  || .-. |  |  |   |  .--.  ||  ||  || .-. ' ")
	fmt.Println("'  '-'  '| '-' '\\   --.|  ||  ||  |' '-' '  |  |   |  |  |  |'  ''  '| `-' | ")
	fmt.Println(" `-----' |  |-'  `----'`--''--'`--' `---'   `--'   `--'  `--' `----'  `---'   ")
	fmt.Println("         `--'               from " + Repository)
}
