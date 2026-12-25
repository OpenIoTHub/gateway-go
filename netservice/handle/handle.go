package handle

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	neturl "net/url"
	"strings"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/accesslog"
	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	connect "github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/conn"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/connect/service"
	"github.com/OpenIoTHub/gateway-go/v2/netservice/services/login"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	"github.com/OpenIoTHub/utils/v2/net/p2p/gateway"
	"github.com/libp2p/go-yamux"
)

const (
	firstMessageTimeout = 60 * time.Second
	pongCloseTimeout    = 10 * time.Second
)

// OnDeleteGatewayJwt 在访问端发来 DeleteGatewayJwt 时调用，参数是该流所属 token 的 RunId。
// 由 services 包在初始化时设置（本包不能反过来依赖它）。
var OnDeleteGatewayJwt func(runId string) error

// OnTrackSession 记录子会话 / P2P / DirectP2P / IPv6 yamux 会话，供删除服务器或优雅退出时一并回收。
var OnTrackSession func(runId string, session *yamux.Session) func()

func init() {
	service.OnDirectSession = HandleSession
}

// HandleStream 读取流上的第一条消息并按类型分发。
// tokenStr 是这条流所属会话登录时用的 token；IPv6 直连的会话没有 token，传空串。
func HandleStream(stream net.Conn, tokenStr string) {
	defer func() {
		if err := recover(); err != nil {
			log.Printf("panic HandleStream: %+v", err)
			stream.Close()
		}
	}()
	_ = stream.SetReadDeadline(time.Now().Add(firstMessageTimeout))
	rawMsg, err := msg.ReadMsg(stream)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		log.Printf("从stream读取数据错误: %v", err)
		stream.Close()
		return
	}
	// 被裁掉或被配置关掉的能力：和不认识这个请求一样，直接关流
	if id := capabilityOf(rawMsg); id != "" && !capability.Enabled(id) {
		log.Printf("能力 %s 未开启，拒绝 %T 请求", id, rawMsg)
		if typ, target, ok := accessOf(rawMsg); ok {
			accesslog.Default.Record(typ, target, accesslog.Disabled)
		}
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
		log.Printf("处理WebSocket连接: %s", accesslog.URL(m.TargetUrl))
		joinErr = connect.JoinWs(stream, m.TargetUrl, m.Protocol, m.Origin)
	case *models.ConnectWss:
		log.Printf("处理WebSocket Secure连接: %s", accesslog.URL(m.TargetUrl))
		joinErr = connect.JoinWss(stream, m.TargetUrl, m.Protocol, m.Origin)
	case *models.ConnectSSH:
		log.Printf("处理SSH连接: %s:%d", m.TargetIP, m.TargetPort)
		joinErr = connect.JoinSSH(stream, m.TargetIP, m.TargetPort, m.UserName, m.PassWord)
	case *models.NewService:
		// 子服务可能一直占着这条流（组播监听、虚拟网卡、下载）：受理时就记，不等它结束；P2P 协商不记（§12.1）
		if m.Type != "DirectP2P" {
			recordService(m)
		}
		joinErr = service.ServiceHdlWithToken(stream, m, tokenStr)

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
		if err := msg.WriteMsg(stream, &models.Pong{}); err != nil {
			log.Printf("发送Pong失败: %v", err)
			stream.Close()
			return
		}
		// 等发起方读完 Pong 并关闭（上限 10s），最后由本端补发 FIN 释放 yamux 流表条目。
		_ = stream.SetReadDeadline(time.Now().Add(pongCloseTimeout))
		var one [1]byte
		_, _ = stream.Read(one[:])
		stream.Close()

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
			session, listener, err := gateway.MakeP2PSessionAsServerWithAuth(stream, m, tokenModel, config.RequireP2PAuth())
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
			session, listener, err := gateway.MakeP2PSessionAsClientWithAuth(stream, m, tokenModel, config.RequireP2PAuth())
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
		if response.Code == 0 {
			accesslog.Default.Record(accesslog.TypeCheck, m.Type+"://"+m.Addr, "")
		} else {
			accesslog.Default.Record(accesslog.TypeCheck, m.Type+"://"+m.Addr, orFailed(response.Message))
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
	// 转发类请求到这里已经知道连没连上目标
	if _, isService := rawMsg.(*models.NewService); !isService {
		if typ, target, ok := accessOf(rawMsg); ok {
			accesslog.Default.Record(typ, target, accessError(rawMsg, target, joinErr))
		}
	}
	if joinErr != nil {
		log.Printf("处理 %T 失败: %v", rawMsg, joinErr)
		stream.Close()
	}
}

// accessOf 返回一条请求在访问日志里的类型与目标；不记入日志的请求（Ping、工作连接、
// 子会话、P2P 协商等）返回 ok=false。目标里不带凭据：SSH 的用户名密码不记，URL 去掉查询串。
func accessOf(m interface{}) (typ, target string, ok bool) {
	switch m := m.(type) {
	case *models.ConnectTCP:
		return accesslog.TypeTCP, accesslog.HostPort(m.TargetIP, m.TargetPort), true
	case *models.ConnectSTCP:
		return accesslog.TypeSTCP, accesslog.HostPort(m.TargetIP, m.TargetPort), true
	case *models.ConnectUDP:
		return accesslog.TypeUDP, accesslog.HostPort(m.TargetIP, m.TargetPort), true
	case *models.ConnectSSH:
		return accesslog.TypeSSH, accesslog.HostPort(m.TargetIP, m.TargetPort), true
	case *models.ConnectWs:
		return accesslog.TypeWs, accesslog.URL(m.TargetUrl), true
	case *models.ConnectWss:
		return accesslog.TypeWss, accesslog.URL(m.TargetUrl), true
	case *models.ConnectSerialPort:
		return accesslog.TypeSerial, m.PortName, true
	case *models.NewService:
		return accesslog.TypeService, serviceTarget(m), true
	}
	return "", "", false
}

// accessError 是失败原因在访问日志里的写法。拨号库的错误信息里会带上完整的目标 URL
// （可能含 userinfo、查询串里的令牌）：换成已经去掉凭据的 target。
func accessError(m interface{}, target string, err error) string {
	if err == nil {
		return ""
	}
	text := orFailed(err.Error())
	switch m := m.(type) {
	case *models.ConnectWs:
		text = sanitizeWsError(text, m.TargetUrl, target)
	case *models.ConnectWss:
		text = sanitizeWsError(text, m.TargetUrl, target)
	}
	return text
}

func sanitizeWsError(text, rawURL, cleanTarget string) string {
	if rawURL != "" {
		text = strings.ReplaceAll(text, rawURL, cleanTarget)
	}
	if u, err := neturl.Parse(rawURL); err == nil {
		if ui := u.User.String(); ui != "" && strings.Contains(text, ui) {
			return "connection failed"
		}
		if u.RawQuery != "" && strings.Contains(text, u.RawQuery) {
			return "connection failed"
		}
		if u.Fragment != "" && strings.Contains(text, u.Fragment) {
			return "connection failed"
		}
	} else if strings.ContainsAny(rawURL, "@?#") {
		return "connection failed"
	}
	return text
}

// serviceTarget 是 NewService 在访问日志里的目标：子服务的类型；文件操作再带上操作和路径，
// matter 带上操作。
func serviceTarget(m *models.NewService) string {
	if m.Type == "matter" {
		var req struct {
			Op string `json:"op"`
		}
		if json.Unmarshal([]byte(m.Config), &req) != nil || req.Op == "" || len(req.Op) > 32 {
			return m.Type
		}
		return m.Type + " " + req.Op
	}
	if m.Type != "files" {
		return m.Type
	}
	var req struct {
		Op   string `json:"op"`
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(m.Config), &req) != nil || req.Op == "" {
		return m.Type
	}
	return m.Type + " " + req.Op + " " + req.Path
}

// recordService 按"网关受不受理"记一条 NewService。
func recordService(m *models.NewService) {
	errText := ""
	if known, enabled := service.Status(m.Type); !known {
		errText = "unknown service type"
	} else if !enabled {
		errText = accesslog.Disabled
	}
	accesslog.Default.Record(accesslog.TypeService, serviceTarget(m), errText)
}

func orFailed(reason string) string {
	if reason == "" {
		return "failed"
	}
	return reason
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
	var untrack func()
	if OnTrackSession != nil {
		runId := ""
		if tokenModel, err := decodeToken(tokenStr); err == nil && tokenModel != nil {
			runId = tokenModel.RunId
		}
		untrack = OnTrackSession(runId, session)
	}
	defer func() {
		if untrack != nil {
			untrack()
		}
		if err := recover(); err != nil {
			log.Printf("panic HandleSession: %+v", err)
		}
		_ = session.GoAway()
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
