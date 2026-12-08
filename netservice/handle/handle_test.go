package handle

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/accesslog"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	gwmodels "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

func testToken(t *testing.T, runId string) string {
	t.Helper()
	token, err := models.GetToken(&models.LoginWithServer{
		LastId: runId,
		Server: &models.Srever{ServerHost: "127.0.0.1", TcpPort: 1, LoginKey: "test-key"},
	}, []string{"gateway"}, 3600)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// request 把 m 当作流上的第一条消息交给 HandleStream，返回访问端这一侧的连接。
func request(t *testing.T, token string, m interface{}) net.Conn {
	t.Helper()
	local, remote := net.Pipe()
	t.Cleanup(func() { local.Close() })
	go HandleStream(remote, token)
	_ = local.SetDeadline(time.Now().Add(5 * time.Second))
	if err := msg.WriteMsg(local, m); err != nil {
		t.Fatal(err)
	}
	return local
}

func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("流应当已经关闭")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("流没有被关闭（读超时）")
	}
}

func TestPingRepliesPong(t *testing.T) {
	c := request(t, "", &models.Ping{})
	reply, err := msg.ReadMsg(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reply.(*models.Pong); !ok {
		t.Fatalf("期望 Pong，得到 %T", reply)
	}
}

// 拨号失败要马上关流，访问端不该等到自己超时。
func TestConnectTCPToClosedPortClosesStream(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	c := request(t, "", &models.ConnectTCP{TargetIP: "127.0.0.1", TargetPort: port})
	expectClosed(t, c)
}

func TestConnectTCPForwards(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 5)
		if _, err := conn.Read(buf); err == nil {
			conn.Write(buf)
		}
	}()

	c := request(t, "", &models.ConnectTCP{TargetIP: "127.0.0.1", TargetPort: ln.Addr().(*net.TCPAddr).Port})
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := c.Read(buf); err != nil || string(buf) != "hello" {
		t.Fatalf("回显 = %q, err = %v", buf, err)
	}
}

// UDP 目标用主机名时要解析它。旧实现把解析不了的主机名当成空地址，连到了网关自己。
func TestConnectUDPResolvesHostName(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 64)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(buf[:n], addr)
		}
	}()
	port := pc.LocalAddr().(*net.UDPAddr).Port

	c := request(t, "", &models.ConnectUDP{TargetIP: "localhost", TargetPort: port})
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := c.Read(buf); err != nil || string(buf) != "hello" {
		t.Fatalf("回显 = %q, err = %v", buf, err)
	}

	// 解析不了的主机名必须失败并关流，而不是连到别处（带空格的名字不合法，不会真的去查 DNS）
	c = request(t, "", &models.ConnectUDP{TargetIP: "not a host name", TargetPort: port})
	expectClosed(t, c)
}

func TestCheckStatus(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	for _, tc := range []struct {
		kind, addr string
		online     bool
	}{
		{"tcp", ln.Addr().String(), true},
		{"tcp", "127.0.0.1:" + strconv.Itoa(closedPort(t)), false},
		{"carrier-pigeon", ln.Addr().String(), false},
	} {
		c := request(t, "", &models.CheckStatusRequest{Type: tc.kind, Addr: tc.addr})
		reply, err := msg.ReadMsg(c)
		if err != nil {
			t.Fatal(err)
		}
		status, ok := reply.(*models.CheckStatusResponse)
		if !ok {
			t.Fatalf("期望 CheckStatusResponse，得到 %T", reply)
		}
		if (status.Code == 0) != tc.online {
			t.Fatalf("%s %s: Code=%d Message=%q", tc.kind, tc.addr, status.Code, status.Message)
		}
	}
}

func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestDeleteGatewayJwt(t *testing.T) {
	orig := OnDeleteGatewayJwt
	t.Cleanup(func() { OnDeleteGatewayJwt = orig })

	t.Run("replies OK and forgets the token's server", func(t *testing.T) {
		forgotten := make(chan string, 1)
		OnDeleteGatewayJwt = func(runId string) error {
			forgotten <- runId
			return nil
		}
		c := request(t, testToken(t, "run-del"), &models.DeleteGatewayJwt{})
		reply, err := msg.ReadMsg(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := reply.(*models.OK); !ok {
			t.Fatalf("期望 OK，得到 %T %+v", reply, reply)
		}
		if got := <-forgotten; got != "run-del" {
			t.Fatalf("删除的 RunId = %q", got)
		}
	})

	t.Run("replies Error when deletion fails", func(t *testing.T) {
		OnDeleteGatewayJwt = func(string) error { return errors.New("boom") }
		c := request(t, testToken(t, "run-del"), &models.DeleteGatewayJwt{})
		reply, err := msg.ReadMsg(c)
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := reply.(*models.Error); !ok || e.Message != "boom" {
			t.Fatalf("期望 Error{boom}，得到 %T %+v", reply, reply)
		}
	})

	// IPv6 直连的会话没有 token（也就没有经过服务器认证），不能让它删掉网关的登录
	t.Run("refuses sessions without a token", func(t *testing.T) {
		OnDeleteGatewayJwt = func(string) error {
			t.Error("没有 token 的会话不应触发删除")
			return nil
		}
		c := request(t, "", &models.DeleteGatewayJwt{})
		reply, err := msg.ReadMsg(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := reply.(*models.Error); !ok {
			t.Fatalf("期望 Error，得到 %T", reply)
		}
	})
}

func TestUnknownServiceRepliesFailure(t *testing.T) {
	c := request(t, "", &models.NewService{Type: "no-such-service"})
	reply, err := msg.ReadMsg(c)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := reply.(*models.JsonResponse); !ok || r.Code != 1 {
		t.Fatalf("期望 Code=1 的 JsonResponse，得到 %T %+v", reply, reply)
	}
}

// 被配置关掉的连接类能力：和不认识这个请求一样，直接关流。
func TestDisabledConnectCapabilityClosesStream(t *testing.T) {
	orig := config.ConfigMode.Capabilities
	config.ConfigMode.Capabilities = &gwmodels.CapabilitiesConfig{Disabled: []string{"udp", "ssh"}}
	defer func() { config.ConfigMode.Capabilities = orig }()

	c := request(t, "", &models.ConnectUDP{TargetIP: "127.0.0.1", TargetPort: 9})
	expectClosed(t, c)
	c = request(t, "", &models.ConnectSSH{TargetIP: "127.0.0.1", TargetPort: 9})
	expectClosed(t, c)
	// 被关闭的能力的请求记入访问日志，原因是 disabled
	if e := waitAccess(t, accesslog.TypeSSH, "127.0.0.1:9"); e.OK || e.Error != accesslog.Disabled {
		t.Fatalf("%+v", e)
	}

	// 核心能力不受影响
	c = request(t, "", &models.Ping{})
	if reply, err := msg.ReadMsg(c); err != nil {
		t.Fatal(err)
	} else if _, ok := reply.(*models.Pong); !ok {
		t.Fatalf("期望 Pong，得到 %T", reply)
	}
}

// findAccess 在访问日志里找一条记录。
func findAccess(typ, target string) (accesslog.Entry, bool) {
	for _, e := range accesslog.Default.Snapshot(0) {
		if e.Type == typ && e.Target == target {
			return e, true
		}
	}
	return accesslog.Entry{}, false
}

func waitAccess(t *testing.T, typ, target string) accesslog.Entry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e, ok := findAccess(typ, target); ok {
			return e
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("访问日志里没有 %s %s：%+v", typ, target, accesslog.Default.Snapshot(0))
	return accesslog.Entry{}
}

func TestAccessLogRecordsTypeTargetAndResult(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	request(t, "", &models.ConnectTCP{TargetIP: "127.0.0.1", TargetPort: port})
	if e := waitAccess(t, accesslog.TypeTCP, "127.0.0.1:"+strconv.Itoa(port)); !e.OK || e.Error != "" {
		t.Fatalf("连上了目标却记成失败：%+v", e)
	}

	// 连不上的目标：记为失败并带原因
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	expectClosed(t, request(t, "", &models.ConnectTCP{TargetIP: "127.0.0.1", TargetPort: closedPort}))
	if e := waitAccess(t, accesslog.TypeTCP, "127.0.0.1:"+strconv.Itoa(closedPort)); e.OK || e.Error == "" {
		t.Fatalf("连不上目标却记成成功：%+v", e)
	}

	// 不认识的子服务
	request(t, "", &models.NewService{Type: "no-such-service"})
	if e := waitAccess(t, accesslog.TypeService, "no-such-service"); e.OK {
		t.Fatalf("不认识的子服务记成了成功：%+v", e)
	}
	// 核心子服务
	request(t, "", &models.NewService{Type: "GetGatewayInfo"})
	if e := waitAccess(t, accesslog.TypeService, "GetGatewayInfo"); !e.OK {
		t.Fatalf("GetGatewayInfo 记成了失败：%+v", e)
	}
}

func TestAccessLogTargetsCarryNoCredentials(t *testing.T) {
	typ, target, ok := accessOf(&models.ConnectSSH{TargetIP: "10.0.0.2", TargetPort: 22, UserName: "root", PassWord: "hunter2"})
	if !ok || typ != accesslog.TypeSSH || target != "10.0.0.2:22" {
		t.Fatalf("%s %q %v", typ, target, ok)
	}
	_, target, _ = accessOf(&models.ConnectWss{TargetUrl: "wss://u:p@cam.lan/live?token=secret"})
	if target != "wss://cam.lan/live" {
		t.Fatal(target)
	}
	_, target, _ = accessOf(&models.NewService{Type: "files", Config: `{"op":"read","path":"/docs/a.txt"}`})
	if target != "files read /docs/a.txt" {
		t.Fatal(target)
	}
	_, target, _ = accessOf(&models.NewService{Type: "files", Config: `not json`})
	if target != "files" {
		t.Fatal(target)
	}
	// matter 带上操作；datagram 只有类型
	for config, want := range map[string]string{
		`{"op":"discover","kinds":["operational"]}`: "matter discover",
		`{"op":"pair"}`: "matter pair",
		`{"kinds":[]}`:  "matter",
		`not json`:      "matter",
		`{"op":"` + strings.Repeat("x", 33) + `"}`: "matter",
	} {
		if _, target, _ = accessOf(&models.NewService{Type: "matter", Config: config}); target != want {
			t.Fatalf("matter %s: target = %q, 期望 %q", config, target, want)
		}
	}
	// datagram、ble、serialList 只有类型（§12.1）
	for _, serviceType := range []string{"datagram", "ble", "serialList"} {
		_, target, _ = accessOf(&models.NewService{Type: serviceType, Config: `{"future":1}`})
		if target != serviceType {
			t.Fatalf("%s: target = %q", serviceType, target)
		}
	}
	if _, _, ok := accessOf(&models.Ping{}); ok {
		t.Fatal("Ping 不应当记入访问日志")
	}
	if _, _, ok := accessOf(&models.NewSubSession{}); ok {
		t.Fatal("子会话不应当记入访问日志")
	}
}

func TestAccessLogErrorDoesNotLeakURLCredentials(t *testing.T) {
	m := &models.ConnectWs{TargetUrl: "ws://u:hunter2@127.0.0.1:1/ws?token=hunter2"}
	_, target, _ := accessOf(m)
	got := accessError(m, target, errors.New("websocket.Dial "+m.TargetUrl+": connection refused"))
	if got != "websocket.Dial ws://127.0.0.1:1/ws: connection refused" {
		t.Fatal(got)
	}
	if accessError(m, target, nil) != "" {
		t.Fatal("成功时原因应当为空")
	}
}
