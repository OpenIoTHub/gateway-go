package handle

import (
	"errors"
	"log"
	"net"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	connect "github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/conn"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/login"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/OpenIoTHub/utils/v2/net/p2p/gateway"
	"github.com/libp2p/go-yamux"
)

// OnDeleteGatewayJwt 在访问端发来 DeleteGatewayJwt 时调用，参数是该流所属 token 的 RunId。
// 由 services 包在初始化时设置（本包不能反过来依赖它）。
var OnDeleteGatewayJwt func(runId string) error

// HandleStream 读取流上的第一条消息并按类型分发。
// tokenStr 是这条流所属会话登录时用的 token；IPv6 直连的会话没有 token，传空串。
func HandleStream(stream net.Conn, tokenStr string) {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("panic HandleStream: %+v", err)
			stream.Close()
		}
	}()
	rawMsg, err := msg.ReadMsg(stream)
	if err != nil {
		log.Printf("从stream读取数据错误: %v", err)
		stream.Close()
		return
	}
	// 被裁掉或被配置关掉的能力：和不认识这个请求一样，直接关流
	if id := capabilityOf(rawMsg); id != "" && !capability.Enabled(id) {
		log.Printf("能力 %s 未开启，拒绝 %T 请求", id, rawMsg)
		stream.Close()
		return
	}
	// 转发类请求：成功时流交给转发协程，失败时在这里关流，让访问端马上知道
	var joinErr error
	switch m := rawMsg.(type) {
	case *models.ConnectTCP:
		log.Printf("处理TCP连接: %s:%d", m.TargetIP, m.TargetPort)
		joinErr = connect.JoinTCP(stream, m.TargetIP, m.TargetPort)
	case *models.ConnectSTCP:
		log.Printf("处理STCP连接: %s:%d", m.TargetIP, m.TargetPort)
		joinErr = connect.JoinSTCP(stream, m.TargetIP, m.TargetPort)
	case *models.ConnectUDP:
		log.Printf("处理UDP连接: %s:%d", m.TargetIP, m.TargetPort)
		joinErr = connect.JoinUDP(stream, m.TargetIP, m.TargetPort)
	case *models.ConnectSerialPort:
		log.Printf("处理串口连接")
		joinErr = connect.JoinSerialPort(stream, m)
	case *models.ConnectWs:
		log.Printf("处理WebSocket连接: %s", m.TargetUrl)
		joinErr = connect.JoinWs(stream, m.TargetUrl, m.Protocol, m.Origin)
	case *models.ConnectWss:
		log.Printf("处理WebSocket Secure连接: %s", m.TargetUrl)
		joinErr = connect.JoinWss(stream, m.TargetUrl, m.Protocol, m.Origin)
	case *models.ConnectSSH:
		log.Printf("处理SSH连接: %s:%d", m.TargetIP, m.TargetPort)
		joinErr = connect.JoinSSH(stream, m.TargetIP, m.TargetPort, m.UserName, m.PassWord)
	case *models.NewService:
		joinErr = service.ServiceHdl(stream, m)

	case *models.NewSubSession:
		log.Printf("创建新的子会话")
		session, err := yamux.Server(stream, yamux.DefaultConfig())
		if err != nil {
			log.Printf("创建yamux会话失败: %v", err)
			stream.Close()
			return
		}
		go HandleSession(session, tokenStr)

	case *models.RequestNewWorkConn:
		log.Println("服务器请求一个新的工作连接")
		stream.Close()
		go newWorkConn(tokenStr)

	case *models.Ping:
		// 不在这里关流：发起方读到 Pong 后自己关（协议约定），先关可能让对方读不到 Pong
		if err := msg.WriteMsg(stream, &models.Pong{}); err != nil {
			log.Printf("发送Pong失败: %v", err)
			stream.Close()
		}

	case *models.ReqNewP2PCtrlAsServer:
		log.Printf("作为listener方式从洞中获取kcp连接")
		tokenModel, err := decodeToken(tokenStr)
		if err != nil {
			log.Printf("无法创建P2P会话: %v", err)
			stream.Close()
			return
		}
		go func() {
			defer recoverP2P(stream)
			session, listener, err := gateway.MakeP2PSessionAsServer(stream, m, tokenModel)
			if listener != nil {
				defer listener.Close()
			}
			if err != nil {
				stream.Close()
				log.Printf("创建P2P服务器会话失败: %v", err)
				return
			}
			HandleSession(session, tokenStr)
		}()
	case *models.ReqNewP2PCtrlAsClient:
		log.Printf("作为dial方式从洞中创建kcp连接")
		tokenModel, err := decodeToken(tokenStr)
		if err != nil {
			log.Printf("无法创建P2P会话: %v", err)
			stream.Close()
			return
		}
		go func() {
			defer recoverP2P(stream)
			session, listener, err := gateway.MakeP2PSessionAsClient(stream, m, tokenModel)
			if listener != nil {
				defer listener.Close()
			}
			if err != nil {
				stream.Close()
				log.Printf("创建P2P客户端会话失败: %v", err)
				return
			}
			HandleSession(session, tokenStr)
		}()

	//	获取检查TCP或者UDP端口状态的请求
	case *models.CheckStatusRequest:
		response := &models.CheckStatusResponse{Code: 1, Message: "type not support"}
		switch m.Type {
		case "tcp", "udp", "tls":
			response.Code, response.Message = service.CheckTcpUdpTls(m.Type, m.Addr)
		}
		if err := msg.WriteMsg(stream, response); err != nil {
			log.Printf("发送检查状态响应失败: %v", err)
		}
		stream.Close()

	//由于用户在服务器账户删掉了这个网关，所有网关删掉服务器登录以供新用户绑定
	case *models.DeleteGatewayJwt:
		deleteGatewayJwt(stream, tokenStr)

	default:
		log.Printf("未知的消息类型: %T", rawMsg)
		stream.Close()
	}
	if joinErr != nil {
		log.Printf("处理 %T 失败: %v", rawMsg, joinErr)
		stream.Close()
	}
}

// capabilityOf 返回一条请求所属的可选能力；核心请求返回空串。
// NewService 的各个子服务在 service.ServiceHdl 里判断。
func capabilityOf(m interface{}) string {
	switch m.(type) {
	case *models.ConnectSTCP:
		return capability.STCP
	case *models.ConnectUDP:
		return capability.UDP
	case *models.ConnectWs, *models.ConnectWss:
		return capability.WS
	case *models.ConnectSSH:
		return capability.SSH
	case *models.ConnectSerialPort:
		return capability.Serial
	case *models.ReqNewP2PCtrlAsServer, *models.ReqNewP2PCtrlAsClient:
		return capability.P2P
	}
	return ""
}

// HandleSession 在一个 yamux 会话（子会话、P2P、IPv6 直连）上接受并处理流，直到会话结束。
func HandleSession(session *yamux.Session, tokenStr string) {
	if session == nil {
		return
	}
	defer func() {
		if err := recover(); err != nil {
			log.Printf("panic HandleSession: %+v", err)
		}
		if err := session.Close(); err != nil {
			log.Printf("关闭session失败: %v", err)
		}
	}()
	for {
		stream, err := session.AcceptStream()
		if err != nil {
			log.Printf("从session接受流失败: %v", err)
			return
		}
		go HandleStream(stream, tokenStr)
	}
}

func decodeToken(tokenStr string) (*models.TokenClaims, error) {
	if tokenStr == "" {
		return nil, errors.New("会话没有绑定token")
	}
	return models.DecodeUnverifiedToken(tokenStr)
}

// recoverP2P 兜住打洞过程里的 panic：它运行在独立的协程里，HandleStream 的 recover 管不到，
// 不兜住的话一次异常的打洞就会让整个网关进程退出。
func recoverP2P(stream net.Conn) {
	if err := recover(); err != nil {
		log.Printf("panic P2P: %+v", err)
		stream.Close()
	}
}

// deleteGatewayJwt 删除这条流所属服务器的登录凭据，并按协议应答 OK / Error。
func deleteGatewayJwt(stream net.Conn, tokenStr string) {
	defer stream.Close()
	reply := func(err error) {
		var m interface{} = &models.OK{}
		if err != nil {
			log.Printf("DeleteGatewayJwt 失败: %v", err)
			m = &models.Error{Code: 1, Message: err.Error()}
		}
		if err := msg.WriteMsg(stream, m); err != nil {
			log.Printf("发送 DeleteGatewayJwt 应答失败: %v", err)
		}
	}
	tokenModel, err := decodeToken(tokenStr)
	if err != nil {
		reply(err)
		return
	}
	if OnDeleteGatewayJwt == nil {
		reply(errors.New("not supported"))
		return
	}
	reply(OnDeleteGatewayJwt(tokenModel.RunId))
}

// 新创建的工作连接
func newWorkConn(tokenStr string) {
	if tokenStr == "" {
		log.Println("token为空，无法创建工作连接")
		return
	}
	conn, err := login.LoginWorkConn(tokenStr)
	if err != nil {
		log.Printf("创建到服务端的工作连接失败: %v", err)
		return
	}
	log.Println("创建到服务端的工作连接成功")
	HandleStream(conn, tokenStr)
}
