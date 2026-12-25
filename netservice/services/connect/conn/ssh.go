package conn

import (
	"io"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

func JoinSSH(stream net.Conn, remoteIP string, remotePort int, userName, passWord string) (err error) {
	deadline := time.Now().Add(dialTimeout)
	rawConn, err := net.DialTimeout("tcp", net.JoinHostPort(remoteIP, strconv.Itoa(remotePort)), dialTimeout)
	if err != nil {
		stream.Close()
		return err
	}
	_ = rawConn.SetDeadline(deadline)
	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, net.JoinHostPort(remoteIP, strconv.Itoa(remotePort)), &ssh.ClientConfig{
		User:            userName,
		Auth:            []ssh.AuthMethod{ssh.Password(passWord)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         dialTimeout,
	})
	if err != nil {
		rawConn.Close()
		stream.Close()
		return err
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	session, err := client.NewSession()
	if err != nil {
		client.Close()
		stream.Close()
		return err
	}
	stdinPipe, err := session.StdinPipe()
	if err != nil {
		session.Close()
		client.Close()
		stream.Close()
		return err
	}
	session.Stdout = stream
	session.Stderr = stream
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := session.RequestPty("xterm", 25, 80, modes); err != nil {
		session.Close()
		client.Close()
		stream.Close()
		return err
	}
	if err := session.Shell(); err != nil {
		session.Close()
		client.Close()
		stream.Close()
		return err
	}
	_ = rawConn.SetDeadline(time.Time{})

	// 握手与启动 shell 成功后异步桥接：保证访问日志即时记录，且客户端先关闭流时立即断开 SSH 会话。
	go func() {
		defer stream.Close()
		defer client.Close()
		defer session.Close()
		go func() {
			_, _ = io.Copy(stdinPipe, stream)
			_ = stdinPipe.Close()
			_ = session.Close()
			_ = client.Close()
		}()
		_ = session.Wait()
	}()
	return nil
}
