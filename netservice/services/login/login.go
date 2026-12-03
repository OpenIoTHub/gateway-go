package login

import (
	"github.com/OpenIoTHub/gateway-go/v2/info"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/libp2p/go-yamux"
	"net"
	"runtime"
	"strconv"
	"time"
)

// dialTimeout 包含域名解析。2 秒在刚开机的路由器、慢的移动网络上不够用，会表现为一直登录不上。
const dialTimeout = 10 * time.Second

// dialServer 连接 token 指向的服务器，并给紧接着的登录报文设好写超时。
func dialServer(token *models.TokenClaims) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(token.Host, strconv.Itoa(token.TcpPort)), dialTimeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(dialTimeout))
	return conn, nil
}

// LoginServer 登录服务器，返回的会话上网关是 yamux Server。
// 服务器不应答登录报文：token 不被接受时它直接断开连接，表现为会话马上结束。
func LoginServer(tokenstr string) (*yamux.Session, error) {
	token, err := models.DecodeUnverifiedToken(tokenstr)
	if err != nil {
		return nil, err
	}
	conn, err := dialServer(token)
	if err != nil {
		return nil, err
	}
	login := &models.GatewayLogin{
		Token:   tokenstr,
		Os:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Version: info.Version,
	}
	if err := msg.WriteMsg(conn, login); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})
	session, err := yamux.Server(conn, yamux.DefaultConfig())
	if err != nil {
		conn.Close()
		return nil, err
	}
	return session, nil
}

func LoginWorkConn(tokenStr string) (net.Conn, error) {
	token, err := models.DecodeUnverifiedToken(tokenStr)
	if err != nil {
		return nil, err
	}
	conn, err := dialServer(token)
	if err != nil {
		return nil, err
	}
	loginWorkConn := &models.GatewayWorkConn{
		RunId:   token.RunId,
		Secret:  tokenStr,
		Version: info.Version,
	}
	if err := msg.WriteMsg(conn, loginWorkConn); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return conn, nil
}
