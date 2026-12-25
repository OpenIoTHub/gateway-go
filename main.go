package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	client "github.com/OpenIoTHub/gateway-go/v2/client"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/gateway-go/v2/services"
	"github.com/urfave/cli/v2"
)

// 旧式的版本注入点（-X main.version=...）。现在的打包方都注入 info 包里的变量，
// 这几个保留下来是为了让还在用旧写法的构建脚本继续得到正确的版本号。
var (
	version = ""
	commit  = ""
	date    = ""
	builtBy = ""
)

func main() {
	client.IsLibrary = false
	info.Adopt(version, commit, date, builtBy)
	if err := newApp().Run(os.Args); err != nil {
		log.Println(err.Error())
		os.Exit(1)
	}
}

// newApp 定义命令行。打包方依赖下面这些，不能改：
//   - `gateway-go -c <配置文件>`：OpenWrt 的 init 脚本、Homebrew 的 service、systemd unit、Docker 镜像的启动方式；
//   - `gateway-go -v` 的输出里带版本号，`gateway-go init --config=<路径>` 生成配置并打印 "config created"：
//     Homebrew formula 的测试。
func newApp() *cli.App {
	configFlag := func() cli.Flag {
		return &cli.StringFlag{
			Name:        "config",
			Aliases:     []string{"c"},
			Value:       config.ConfigFilePath,
			Usage:       "config file path",
			EnvVars:     []string{"GatewayConfigFilePath"},
			Destination: &config.ConfigFilePath,
		}
	}
	app := cli.NewApp()
	app.Name = "gateway-go"
	app.Usage = "-c [config file path]"
	app.Version = info.BuildVersion(version, commit, date, builtBy)
	app.Commands = []*cli.Command{
		{
			Name:    "init",
			Aliases: []string{"i"},
			Usage:   "init config file",
			Flags:   []cli.Flag{configFlag()},
			Action: func(c *cli.Context) error {
				return config.InitConfigFile()
			},
		},
		{
			Name:    "test",
			Aliases: []string{"t"},
			Usage:   "test this command",
			Action: func(c *cli.Context) error {
				fmt.Println("ok")
				return nil
			},
		},
	}
	var requireP2PAuth bool
	app.Flags = []cli.Flag{
		configFlag(),
		&cli.StringFlag{
			Name:        "token",
			Aliases:     []string{"t"},
			Value:       config.GatewayLoginToken,
			Usage:       "login server by gateway token",
			EnvVars:     []string{"GatewayLoginToken"},
			Destination: &config.GatewayLoginToken,
		},
		&cli.IntFlag{
			Name:        "grpc-port",
			Value:       client.GRpcPort,
			Usage:       "local gRPC port",
			EnvVars:     []string{"GatewayGrpcPort"},
			Destination: &client.GRpcPort,
		},
		&cli.BoolFlag{
			Name:        "ipv6-listen",
			Value:       config.EnableIPv6Listen,
			Usage:       "enable inbound IPv6 direct listener",
			Destination: &config.EnableIPv6Listen,
		},
		&cli.BoolFlag{
			Name:        "require-p2p-auth",
			Value:       config.EnvBool("GatewayRequireP2PAuth", false),
			Usage:       "require mutual DirectAuth on P2P and IPv6 direct connections",
			Destination: &requireP2PAuth,
		},
	}
	app.Action = func(c *cli.Context) error {
		if requireP2PAuth {
			config.SetRuntimeRequireP2PAuth(true)
		}
		run()
		return nil
	}
	return app
}

// run 启动网关并一直运行。
func run() {
	info.PrintLogo()
	if config.GatewayLoginToken != "" {
		services.StartWithToken(config.GatewayLoginToken)
	} else {
		// 配置文件不存在时先生成一份（Homebrew 的 service 指向的路径在首次启动时就不存在）。
		// 生成失败也继续：网关仍然可以通过局域网里的 App 绑定，只是重启后要重新绑定
		if _, err := os.Stat(config.ConfigFilePath); err != nil {
			if err := config.InitConfigFile(); err != nil {
				log.Println(err)
			}
		}
		services.StartWithConfigFile()
	}
	client.Run()
	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
	client.Shutdown()
}

// Run 供把本程序构建成 C 库的宿主调用（scripts/build_libs）。
//
//export Run
func Run() {
	client.Run()
}
