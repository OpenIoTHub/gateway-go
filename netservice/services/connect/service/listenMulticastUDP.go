package service

import (
	"github.com/OpenIoTHub/utils/v2/io"
	"github.com/OpenIoTHub/utils/v2/models"
	"net"
	"strconv"
)

func ListenMulticastUDP(stream net.Conn, service *models.NewService) error {
	host, port, err := net.SplitHostPort(service.Config)
	if err != nil {
		stream.Close()
		return err
	}
	portInt, err := strconv.Atoi(port)
	if err != nil {
		stream.Close()
		return err
	}
	l, err := net.ListenMulticastUDP("udp4", nil, &net.UDPAddr{
		IP:   net.ParseIP(host),
		Port: portInt,
	})
	if err != nil {
		stream.Close()
		return err
	}

	go io.Join(stream, l)
	return nil
}
