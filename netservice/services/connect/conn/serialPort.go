package conn

import (
	"github.com/OpenIoTHub/utils/v2/io"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/jacobsa/go-serial/serial"
	"net"
)

func JoinSerialPort(stream net.Conn, m *models.ConnectSerialPort) error {
	options := serial.OpenOptions(*m)
	if options.DataBits == 0 {
		options.DataBits = 8
	}
	if options.StopBits == 0 {
		options.StopBits = 1
	}
	if options.MinimumReadSize == 0 {
		options.MinimumReadSize = 1
	}
	conn, err := serial.Open(options)
	if err != nil {
		stream.Close()
		return err
	}
	go io.Join(stream, conn)
	return nil
}
