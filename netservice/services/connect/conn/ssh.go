package conn

import (
	"golang.org/x/crypto/ssh"
	"net"
	"strconv"
)

func JoinSSH(stream net.Conn, remoteIP string, remotePort int, userName, passWord string) (err error) {
	defer stream.Close()
	client, err := ssh.Dial("tcp", net.JoinHostPort(remoteIP, strconv.Itoa(remotePort)), &ssh.ClientConfig{
		User:            userName,
		Auth:            []ssh.AuthMethod{ssh.Password(passWord)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         dialTimeout,
	})
	if err != nil {
		return err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdout = stream
	session.Stderr = stream
	session.Stdin = stream
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	err = session.RequestPty("xterm", 25, 80, modes)
	if err != nil {
		return err
	}

	err = session.Shell()
	if err != nil {
		return err
	}
	// shell 退出码非 0 不算转发失败
	_ = session.Wait()
	return nil
}
