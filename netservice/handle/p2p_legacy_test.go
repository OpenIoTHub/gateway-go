package handle

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	nettool "github.com/OpenIoTHub/utils/v2/net"
	"github.com/OpenIoTHub/utils/v2/net/p2p/gateway"
	"github.com/libp2p/go-yamux"
	"github.com/xtaci/kcp-go/v5"
)

func startMockUDPApiServer(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 256)
		for {
			_, addr, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteToUDP([]byte(addr.String()), addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func testTokenWithPorts(t *testing.T, runId string, tcpPort, udpApiPort int) string {
	t.Helper()
	token, err := models.GetToken(&models.LoginWithServer{
		LastId: runId,
		Server: &models.Srever{
			ServerHost: "127.0.0.1",
			TcpPort:    tcpPort,
			UdpApiPort: udpApiPort,
			LoginKey:   "test-key",
		},
	}, []string{"gateway"}, 3600)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func verifyYamuxPingStream(t *testing.T, sess *yamux.Session) {
	t.Helper()
	s, err := sess.Open()
	if err != nil {
		t.Fatalf("open yamux stream: %v", err)
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	if err := msg.WriteMsg(s, &models.Ping{}); err != nil {
		t.Fatalf("write Ping: %v", err)
	}
	reply, err := msg.ReadMsg(s)
	if err != nil {
		t.Fatalf("read Pong: %v", err)
	}
	if _, ok := reply.(*models.Pong); !ok {
		t.Fatalf("expected Pong, got %T", reply)
	}
}

func TestLegacyP2PAsServerAuthUpgrade(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() { config.SetRequireP2PAuth(origRequire) })
	config.SetRequireP2PAuth(true)

	udpApiPort := startMockUDPApiServer(t)
	tok := testTokenWithPorts(t, "run-p2p-srv", 1, udpApiPort)

	clientUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()
	cAddr := clientUDP.LocalAddr().(*net.UDPAddr)

	const clientToken = "11223344556677889900aabbccddeeff"
	c := request(t, tok, &models.ReqNewP2PCtrlAsServer{
		IntranetIp:   cAddr.IP.String(),
		IntranetPort: cAddr.Port,
		ExternalIp:   cAddr.IP.String(),
		ExternalPort: cAddr.Port,
		AuthToken:    clientToken,
	})

	raw, err := msg.ReadMsg(c)
	if err != nil {
		t.Fatalf("read UDPAddr: %v", err)
	}
	gwAddr, ok := raw.(*net.UDPAddr)
	if !ok {
		t.Fatalf("expected *net.UDPAddr, got %T", raw)
	}
	if !strings.HasPrefix(gwAddr.Zone, gateway.AuthZonePrefix) {
		t.Fatalf("expected Zone prefix %q, got %q", gateway.AuthZonePrefix, gwAddr.Zone)
	}
	gwToken := strings.TrimPrefix(gwAddr.Zone, gateway.AuthZonePrefix)
	if len(gwToken) != 32 {
		t.Fatalf("expected 32-hex gwToken, got %q", gwToken)
	}

	time.Sleep(1200 * time.Millisecond)

	dialAddr := (&net.UDPAddr{IP: gwAddr.IP, Port: gwAddr.Port}).String()
	kcpConn, err := kcp.NewConn(dialAddr, nil, 10, 3, clientUDP)
	if err != nil {
		t.Fatalf("kcp.NewConn: %v", err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	if err := msg.WriteMsg(kcpConn, &models.JsonResponse{
		Code:   0,
		Msg:    "DirectAuth",
		Result: clientToken,
	}); err != nil {
		t.Fatal(err)
	}
	_ = kcpConn.SetDeadline(time.Now().Add(5 * time.Second))
	reply, err := msg.ReadMsg(kcpConn)
	if err != nil {
		t.Fatal(err)
	}
	_ = kcpConn.SetDeadline(time.Time{})
	resp, ok := reply.(*models.JsonResponse)
	if !ok || resp.Code != 0 || resp.Msg != "DirectAuthOk" || resp.Result != gwToken {
		t.Fatalf("unexpected DirectAuthOk: %+v", reply)
	}

	sess, err := yamux.Client(kcpConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	verifyYamuxPingStream(t, sess)
}

func TestLegacyP2PAsServerRequireP2PAuthAndCompat(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() { config.SetRequireP2PAuth(origRequire) })

	udpApiPort := startMockUDPApiServer(t)
	tok := testTokenWithPorts(t, "run-p2p-compat", 1, udpApiPort)

	// When RequireP2PAuth=true, empty AuthToken is rejected immediately.
	config.SetRequireP2PAuth(true)
	c := request(t, tok, &models.ReqNewP2PCtrlAsServer{
		ExternalIp:   "127.0.0.1",
		ExternalPort: 9999,
	})
	expectClosed(t, c)

	// When RequireP2PAuth=false, empty AuthToken uses legacy Ping/Pong.
	config.SetRequireP2PAuth(false)
	clientUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()
	cAddr := clientUDP.LocalAddr().(*net.UDPAddr)

	c2 := request(t, tok, &models.ReqNewP2PCtrlAsServer{
		IntranetIp:   cAddr.IP.String(),
		IntranetPort: cAddr.Port,
		ExternalIp:   cAddr.IP.String(),
		ExternalPort: cAddr.Port,
	})
	raw, err := msg.ReadMsg(c2)
	if err != nil {
		t.Fatal(err)
	}
	gwAddr := raw.(*net.UDPAddr)
	if gwAddr.Zone != "" {
		t.Fatalf("legacy response must have empty Zone, got %q", gwAddr.Zone)
	}

	time.Sleep(1200 * time.Millisecond)
	kcpConn, err := kcp.NewConn(gwAddr.String(), nil, 10, 3, clientUDP)
	if err != nil {
		t.Fatal(err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	if err := msg.WriteMsg(kcpConn, &models.Ping{}); err != nil {
		t.Fatal(err)
	}
	_ = kcpConn.SetDeadline(time.Now().Add(5 * time.Second))
	reply, err := msg.ReadMsg(kcpConn)
	if err != nil {
		t.Fatal(err)
	}
	_ = kcpConn.SetDeadline(time.Time{})
	if _, ok := reply.(*models.Pong); !ok {
		t.Fatalf("expected legacy Pong, got %T", reply)
	}
	sess, err := yamux.Client(kcpConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	verifyYamuxPingStream(t, sess)
}

func TestLegacyP2PAsClientAuthUpgradeAndRequireP2PAuth(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() { config.SetRequireP2PAuth(origRequire) })
	config.SetRequireP2PAuth(true)

	udpApiPort := startMockUDPApiServer(t)
	tok := testTokenWithPorts(t, "run-p2p-cli", 1, udpApiPort)

	// Empty AuthToken rejected when RequireP2PAuth=true.
	cReject := request(t, tok, &models.ReqNewP2PCtrlAsClient{
		ExternalIp:   "127.0.0.1",
		ExternalPort: 9999,
	})
	expectClosed(t, cReject)

	// Upgraded AsClient with AuthToken.
	kcpLis, err := kcp.ListenWithOptions("127.0.0.1:0", nil, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer kcpLis.Close()
	cAddr := kcpLis.Addr().(*net.UDPAddr)

	const clientToken = "ffeeddccbbaa00998877665544332211"
	c := request(t, tok, &models.ReqNewP2PCtrlAsClient{
		IntranetIp:   cAddr.IP.String(),
		IntranetPort: cAddr.Port,
		ExternalIp:   cAddr.IP.String(),
		ExternalPort: cAddr.Port,
		AuthToken:    clientToken,
	})

	raw, err := msg.ReadMsg(c)
	if err != nil {
		t.Fatal(err)
	}
	gwAddr, ok := raw.(*net.UDPAddr)
	if !ok || !strings.HasPrefix(gwAddr.Zone, gateway.AuthZonePrefix) {
		t.Fatalf("expected UDPAddr with auth zone, got %+v", raw)
	}
	gwToken := strings.TrimPrefix(gwAddr.Zone, gateway.AuthZonePrefix)

	if err := msg.WriteMsg(c, &models.OK{}); err != nil {
		t.Fatal(err)
	}
	c.Close()

	_ = kcpLis.SetDeadline(time.Now().Add(5 * time.Second))
	kcpConn, err := kcpLis.AcceptKCP()
	if err != nil {
		t.Fatal(err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	_ = kcpConn.SetDeadline(time.Now().Add(5 * time.Second))
	first, err := msg.ReadMsg(kcpConn)
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := first.(*models.JsonResponse)
	if !ok || resp.Code != 0 || resp.Msg != "DirectAuthOk" || resp.Result != gwToken {
		t.Fatalf("unexpected DirectAuthOk: %+v", first)
	}
	if err := msg.WriteMsg(kcpConn, &models.JsonResponse{
		Code:   0,
		Msg:    "DirectAuth",
		Result: clientToken,
	}); err != nil {
		t.Fatal(err)
	}
	_ = kcpConn.SetDeadline(time.Time{})

	sess, err := yamux.Client(kcpConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	verifyYamuxPingStream(t, sess)
}
