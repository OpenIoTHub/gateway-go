package tapTun

import (
	"fmt"
	"github.com/OpenIoTHub/utils/v2/io"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/water"
	"net"
	"os/exec"
	"time"
)

func NewTun(stream net.Conn, service *models.NewService) error {

	return NewTap(stream, service)
}

func NewTap(stream net.Conn, service *models.NewService) error {
	config := water.Config{
		DeviceType: water.TAP,
	}
	config.Name = "OpenIoTHub" + fmt.Sprintf("-%d", time.Now().UTC().Unix())
	ifce, err := water.New(config)
	if err != nil {
		return err
	}
	// 配置失败时要把刚建的虚拟网卡关掉，否则每次失败的请求都留下一个网卡
	cmd1 := exec.Command("ip", "addr", "add", "192.168.69.1/24", "dev", ifce.Name())
	err = cmd1.Run()
	if err != nil {
		ifce.Close()
		return err
	}
	cmd2 := exec.Command("ip", "link", "set", "dev", ifce.Name(), "up")
	err = cmd2.Run()
	if err != nil {
		ifce.Close()
		return err
	}
	go io.Join(stream, ifce)
	return nil
}
