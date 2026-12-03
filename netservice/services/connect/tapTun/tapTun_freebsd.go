package tapTun

import (
	"errors"
	"github.com/OpenIoTHub/utils/v2/models"
	"net"
)

func NewTun(stream net.Conn, service *models.NewService) error {

	return NewTap(stream, service)
}

func NewTap(stream net.Conn, service *models.NewService) error {
	return errors.New("tap/tun is not supported on freebsd")
}
