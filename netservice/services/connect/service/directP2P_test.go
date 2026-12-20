package service

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/chans"
	"github.com/OpenIoTHub/gateway-go/v2/config"
	gwmodels "github.com/OpenIoTHub/gateway-go/v2/models"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	nettool "github.com/OpenIoTHub/utils/v2/net"
	"github.com/libp2p/go-yamux"
	"github.com/xtaci/kcp-go/v5"
)

func makeTestToken(t *testing.T, tcpPort, udpApiPort int) string {
	t.Helper()
	tok, err := models.GetToken(&models.LoginWithServer{
		LastId: "test-run-id",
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
	return tok
}

func captureDirectSessions(t *testing.T) chan *yamux.Session {
	t.Helper()
	orig := OnDirectSession
	ch := make(chan *yamux.Session, 4)
	OnDirectSession = func(sess *yamux.Session, _ string) {
		ch <- sess
		// Serve Ping/Pong on accepted yamux streams until session closes.
		for {
			s, err := sess.AcceptStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				m, err := msg.ReadMsg(c)
				if err != nil {
					return
				}
				if _, ok := m.(*models.Ping); ok {
					_ = msg.WriteMsg(c, &models.Pong{})
				}
			}(s)
		}
	}
	t.Cleanup(func() { OnDirectSession = orig })
	return ch
}

func callDirectP2P(t *testing.T, tokenStr string, req DirectP2PRequest) (*models.JsonResponse, *DirectP2PResponse) {
	t.Helper()
	cfgBytes, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	defer c1.Close()

	go func() {
		_ = ServiceHdlWithToken(c2, &models.NewService{
			Type:   "DirectP2P",
			Config: string(cfgBytes),
		}, tokenStr)
	}()

	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	raw, err := msg.ReadMsg(c1)
	if err != nil {
		t.Fatalf("read DirectP2P JsonResponse: %v", err)
	}
	jresp, ok := raw.(*models.JsonResponse)
	if !ok {
		t.Fatalf("expected *models.JsonResponse, got %T", raw)
	}
	if jresp.Code != 0 {
		return jresp, nil
	}
	var dresp DirectP2PResponse
	if err := json.Unmarshal([]byte(jresp.Result), &dresp); err != nil {
		t.Fatalf("unmarshal DirectP2PResponse %q: %v", jresp.Result, err)
	}
	return jresp, &dresp
}

func clientDirectAuthAndVerifyYamux(t *testing.T, conn net.Conn, clientToken, expectedGwToken string, gwSessCh chan *yamux.Session) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := msg.WriteMsg(conn, &models.JsonResponse{
		Code:   0,
		Msg:    "DirectAuth",
		Result: clientToken,
	}); err != nil {
		t.Fatalf("write DirectAuth: %v", err)
	}
	reply, err := msg.ReadMsg(conn)
	if err != nil {
		t.Fatalf("read DirectAuthOk: %v", err)
	}
	resp, ok := reply.(*models.JsonResponse)
	if !ok || resp.Code != 0 || resp.Msg != "DirectAuthOk" || resp.Result != expectedGwToken {
		t.Fatalf("unexpected DirectAuthOk: %+v (want gwToken=%q)", reply, expectedGwToken)
	}
	_ = conn.SetDeadline(time.Time{})

	clientSess, err := yamux.Client(conn, yamux.DefaultConfig())
	if err != nil {
		t.Fatalf("yamux.Client: %v", err)
	}
	defer clientSess.Close()

	select {
	case gwSess := <-gwSessCh:
		defer gwSess.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for gateway yamux session")
	}

	s, err := clientSess.Open()
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	if err := msg.WriteMsg(s, &models.Ping{}); err != nil {
		t.Fatalf("write Ping: %v", err)
	}
	pong, err := msg.ReadMsg(s)
	if err != nil {
		t.Fatalf("read Pong: %v", err)
	}
	if _, ok := pong.(*models.Pong); !ok {
		t.Fatalf("expected Pong, got %T", pong)
	}
}

func TestDirectAuthPassAndWrongTokenReject(t *testing.T) {
	const clientTok = "0123456789abcdef0123456789abcdef"
	const gwTok = "fedcba9876543210fedcba9876543210"

	t.Run("pass", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		errCh := make(chan error, 1)
		go func() {
			errCh <- gatewayDirectAuth(c2, clientTok, gwTok)
		}()

		if err := msg.WriteMsg(c1, &models.JsonResponse{Code: 0, Msg: "DirectAuth", Result: clientTok}); err != nil {
			t.Fatal(err)
		}
		reply, err := msg.ReadMsg(c1)
		if err != nil {
			t.Fatal(err)
		}
		resp, ok := reply.(*models.JsonResponse)
		if !ok || resp.Code != 0 || resp.Msg != "DirectAuthOk" || resp.Result != gwTok {
			t.Fatalf("unexpected DirectAuthOk: %+v", reply)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("gatewayDirectAuth error: %v", err)
		}
	})

	t.Run("wrong token rejected", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		errCh := make(chan error, 1)
		go func() {
			errCh <- gatewayDirectAuth(c2, clientTok, gwTok)
		}()

		_ = msg.WriteMsg(c1, &models.JsonResponse{Code: 0, Msg: "DirectAuth", Result: "00000000000000000000000000000000"})
		if err := <-errCh; err == nil {
			t.Fatal("expected error on wrong token")
		}
	})

	t.Run("non-DirectAuth message rejected", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		errCh := make(chan error, 1)
		go func() {
			errCh <- gatewayDirectAuth(c2, clientTok, gwTok)
		}()

		_ = msg.WriteMsg(c1, &models.Ping{})
		if err := <-errCh; err == nil {
			t.Fatal("expected error on Ping instead of DirectAuth")
		}
	})
}

func TestDirectP2PGatedByP2PCapability(t *testing.T) {
	orig := config.ConfigMode.Capabilities
	config.ConfigMode.Capabilities = &gwmodels.CapabilitiesConfig{Disabled: []string{"p2p"}}
	t.Cleanup(func() { config.ConfigMode.Capabilities = orig })

	jresp, _ := callDirectP2P(t, "", DirectP2PRequest{
		Mode:      "lan_tcp",
		AuthToken: "0123456789abcdef0123456789abcdef",
	})
	if jresp.Code != 1 || jresp.Result != "Unknown service type" {
		t.Fatalf("expected Unknown service type when p2p disabled, got %+v", jresp)
	}
}

func TestGetIPv6AddrAuthUpgrade(t *testing.T) {
	origRequire := config.RequireP2PAuth()
	t.Cleanup(func() {
		config.SetRequireP2PAuth(origRequire)
		config.ClearIPv6AuthCache()
	})
	// Prime publicIPv6 cache so the test never hits the network.
	publicIPv6Cache.mu.Lock()
	origAddr, origFetched := publicIPv6Cache.addr, publicIPv6Cache.fetched
	publicIPv6Cache.addr = "2001:db8::1"
	publicIPv6Cache.fetched = time.Now()
	publicIPv6Cache.mu.Unlock()
	t.Cleanup(func() {
		publicIPv6Cache.mu.Lock()
		publicIPv6Cache.addr = origAddr
		publicIPv6Cache.fetched = origFetched
		publicIPv6Cache.mu.Unlock()
	})

	// Drain any queued ClientTaskChan items.
	for len(chans.ClientTaskChan) > 0 {
		<-chans.ClientTaskChan
	}

	// 1. RequireP2PAuth=true rejects empty AuthToken.
	config.SetRequireP2PAuth(true)
	c1, c2 := net.Pipe()
	go func() {
		_ = GetIPv6Addr(c2, &models.NewService{
			Type:   "GetIPv6Addr",
			Config: `{"RunId":"","Ipv6AddrIp":"2001:db8::2","Ipv6AddrPort":40000}`,
		})
	}()
	raw, err := msg.ReadMsg(c1)
	c1.Close()
	if err != nil {
		t.Fatal(err)
	}
	if jr, ok := raw.(*models.JsonResponse); !ok || jr.Code != 1 {
		t.Fatalf("expected Code=1 rejection, got %+v", raw)
	}

	// 2. Request with AuthToken returns GwToken, populates single-use cache, and forwards AuthToken to ClientTaskChan.
	config.ClearIPv6AuthCache()
	const clientTok = "abcdef0123456789abcdef0123456789"
	c3, c4 := net.Pipe()
	go func() {
		_ = GetIPv6Addr(c4, &models.NewService{
			Type:   "GetIPv6Addr",
			Config: fmt.Sprintf(`{"RunId":"","Ipv6AddrIp":"2001:db8::2","Ipv6AddrPort":40001,"AuthToken":%q}`, clientTok),
		})
	}()
	raw, err = msg.ReadMsg(c3)
	c3.Close()
	if err != nil {
		t.Fatal(err)
	}
	jr := raw.(*models.JsonResponse)
	if jr.Code != 0 {
		t.Fatalf("expected Code=0, got %+v", jr)
	}
	var respTask gwmodels.Ipv6ClientHandleTask
	if err := json.Unmarshal([]byte(jr.Result), &respTask); err != nil {
		t.Fatal(err)
	}
	if len(respTask.AuthToken) != 32 {
		t.Fatalf("expected 32-hex AuthToken in GetIPv6Addr response, got %q", respTask.AuthToken)
	}
	gwTok, ok := config.ConsumeIPv6Auth(clientTok)
	if !ok || gwTok != respTask.AuthToken {
		t.Fatalf("cache mismatch: (%q, %v), want %q", gwTok, ok, respTask.AuthToken)
	}
	select {
	case queued := <-chans.ClientTaskChan:
		if queued.AuthToken != clientTok || queued.Ipv6AddrPort != 40001 {
			t.Fatalf("unexpected queued task: %+v", queued)
		}
	case <-time.After(time.Second):
		t.Fatal("expected ClientTaskChan entry")
	}
}

func TestDirectP2PLanTCP(t *testing.T) {
	origLocal := localIPv4AddrsFn
	localIPv4AddrsFn = func() []string { return []string{"127.0.0.1"} }
	t.Cleanup(func() { localIPv4AddrsFn = origLocal })

	gwSessCh := captureDirectSessions(t)
	const clientTok = "11112222333344445555666677778888"

	jresp, dresp := callDirectP2P(t, "", DirectP2PRequest{
		Mode:      "lan_tcp",
		AuthToken: clientTok,
	})
	if jresp.Code != 0 || jresp.Msg != "OK" {
		t.Fatalf("unexpected JsonResponse: %+v", jresp)
	}
	if dresp.Mode != "lan_tcp" || len(dresp.GwToken) != 32 || len(dresp.Endpoints) != 1 {
		t.Fatalf("unexpected DirectP2PResponse: %+v", dresp)
	}

	conn, err := net.DialTimeout("tcp4", dresp.Endpoints[0], 3*time.Second)
	if err != nil {
		t.Fatalf("dial lan_tcp endpoint %s: %v", dresp.Endpoints[0], err)
	}
	defer conn.Close()

	clientDirectAuthAndVerifyYamux(t, conn, clientTok, dresp.GwToken, gwSessCh)

	// Listener must be closed immediately after accepting 1 connection.
	time.Sleep(50 * time.Millisecond)
	if c2, err := net.DialTimeout("tcp4", dresp.Endpoints[0], 300*time.Millisecond); err == nil {
		c2.Close()
		t.Fatal("lan_tcp listener should have been closed after first accept")
	}
}

func TestDirectP2PUPnPTCPAndPortMappers(t *testing.T) {
	t.Run("upnp_tcp accept deletes mapping immediately", func(t *testing.T) {
		origMapper := portMapperFn
		t.Cleanup(func() { portMapperFn = origMapper })

		var deleted atomic.Int32
		portMapperFn = func(localPort int) (string, int, func(), error) {
			return "127.0.0.1", localPort, func() { deleted.Add(1) }, nil
		}

		gwSessCh := captureDirectSessions(t)
		const clientTok = "aaaa1111bbbb2222cccc3333dddd4444"
		jresp, dresp := callDirectP2P(t, "", DirectP2PRequest{
			Mode:      "upnp_tcp",
			AuthToken: clientTok,
		})
		if jresp.Code != 0 || jresp.Msg != "OK" || len(dresp.Endpoints) != 1 {
			t.Fatalf("unexpected response: %+v / %+v", jresp, dresp)
		}

		conn, err := net.DialTimeout("tcp4", dresp.Endpoints[0], 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()

		clientDirectAuthAndVerifyYamux(t, conn, clientTok, dresp.GwToken, gwSessCh)

		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && deleted.Load() == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if deleted.Load() != 1 {
			t.Fatalf("expected cleanup called once on accept, got %d", deleted.Load())
		}
	})

	t.Run("NAT-PMP wire protocol", func(t *testing.T) {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()

		var delSeen atomic.Bool
		go func() {
			buf := make([]byte, 64)
			for {
				n, from, err := pc.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n >= 2 && buf[0] == 0 && buf[1] == 0 {
					var resp [12]byte
					resp[0] = 0
					resp[1] = 128
					copy(resp[8:12], net.IPv4(203, 0, 113, 7).To4())
					_, _ = pc.WriteToUDP(resp[:], from)
				} else if n >= 12 && buf[0] == 0 && buf[1] == 2 {
					life := binary.BigEndian.Uint32(buf[8:12])
					if life == 0 {
						delSeen.Store(true)
						continue
					}
					var resp [16]byte
					resp[0] = 0
					resp[1] = 130
					copy(resp[8:10], buf[4:6])
					binary.BigEndian.PutUint16(resp[10:12], 54321)
					binary.BigEndian.PutUint32(resp[12:16], life)
					_, _ = pc.WriteToUDP(resp[:], from)
				}
			}
		}()

		extIP, extPort, cleanup, err := natpmpMapTCPAddr(pc.LocalAddr().(*net.UDPAddr), 12345, 300)
		if err != nil {
			t.Fatal(err)
		}
		if extIP != "203.0.113.7" || extPort != 54321 {
			t.Fatalf("got %s:%d", extIP, extPort)
		}
		cleanup()
		time.Sleep(50 * time.Millisecond)
		if !delSeen.Load() {
			t.Fatal("NAT-PMP delete request not received")
		}
	})

	t.Run("PCP wire protocol", func(t *testing.T) {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()

		var delSeen atomic.Bool
		go func() {
			buf := make([]byte, 128)
			for {
				n, from, err := pc.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n >= 60 && buf[0] == 2 && buf[1] == 1 {
					life := binary.BigEndian.Uint32(buf[4:8])
					if life == 0 {
						delSeen.Store(true)
						continue
					}
					var resp [60]byte
					resp[0] = 2
					resp[1] = 0x81
					binary.BigEndian.PutUint32(resp[4:8], life)
					copy(resp[24:36], buf[24:36]) // echo nonce
					resp[36] = 6
					copy(resp[40:42], buf[40:42])
					binary.BigEndian.PutUint16(resp[42:44], 45678)
					resp[54] = 0xff
					resp[55] = 0xff
					copy(resp[56:60], net.IPv4(198, 51, 100, 9).To4())
					_, _ = pc.WriteToUDP(resp[:], from)
				}
			}
		}()

		extIP, extPort, cleanup, err := pcpMapTCPAddr(pc.LocalAddr().(*net.UDPAddr), net.IPv4(192, 168, 1, 10), 12345, 300)
		if err != nil {
			t.Fatal(err)
		}
		if extIP != "198.51.100.9" || extPort != 45678 {
			t.Fatalf("got %s:%d", extIP, extPort)
		}
		cleanup()
		time.Sleep(50 * time.Millisecond)
		if !delSeen.Load() {
			t.Fatal("PCP delete request not received")
		}
	})

	t.Run("UPnP SOAP AddPortMapping and DeletePortMapping", func(t *testing.T) {
		var added, deleted atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			action := r.Header.Get("SOAPACTION")
			body, _ := io.ReadAll(r.Body)
			switch {
			case strings.Contains(action, "GetExternalIPAddress"):
				_, _ = w.Write([]byte(`<s:Envelope><s:Body><u:GetExternalIPAddressResponse><NewExternalIPAddress>203.0.113.55</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`))
			case strings.Contains(action, "AddPortMapping"):
				if strings.Contains(string(body), "<NewLeaseDuration>300</NewLeaseDuration>") {
					added.Store(true)
				}
				_, _ = w.Write([]byte(`<s:Envelope><s:Body><u:AddPortMappingResponse/></s:Body></s:Envelope>`))
			case strings.Contains(action, "DeletePortMapping"):
				deleted.Store(true)
				_, _ = w.Write([]byte(`<s:Envelope><s:Body><u:DeletePortMappingResponse/></s:Body></s:Envelope>`))
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		defer srv.Close()

		extIP, extPort, cleanup, err := upnpMapTCPFromControlURL(srv.URL, "urn:schemas-upnp-org:service:WANIPConnection:1", "192.168.1.20", 33333, 300)
		if err != nil {
			t.Fatal(err)
		}
		if extIP != "203.0.113.55" || extPort != 33333 || !added.Load() {
			t.Fatalf("unexpected UPnP result: %s:%d added=%v", extIP, extPort, added.Load())
		}
		cleanup()
		if !deleted.Load() {
			t.Fatal("UPnP DeletePortMapping not called")
		}
	})
}

func TestDirectP2PIPv6UDP(t *testing.T) {
	clientUDP, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Skipf("no IPv6 loopback available: %v", err)
	}
	defer clientUDP.Close()

	origV6 := localGlobalIPv6AddrsFn
	localGlobalIPv6AddrsFn = func() []string { return []string{"::1"} }
	t.Cleanup(func() { localGlobalIPv6AddrsFn = origV6 })

	gwSessCh := captureDirectSessions(t)
	const clientTok = "66666666666666667777777777777777"
	clientEp := net.JoinHostPort("::1", strconv.Itoa(clientUDP.LocalAddr().(*net.UDPAddr).Port))

	jresp, dresp := callDirectP2P(t, "", DirectP2PRequest{
		Mode:      "ipv6_udp",
		AuthToken: clientTok,
		Endpoints: []string{clientEp},
	})
	if jresp.Code != 0 || dresp.Mode != "ipv6_udp" || len(dresp.Endpoints) != 1 {
		t.Fatalf("unexpected ipv6_udp response: %+v / %+v", jresp, dresp)
	}

	gwAddr, err := net.ResolveUDPAddr("udp6", dresp.Endpoints[0])
	if err != nil {
		t.Fatal(err)
	}

	// Send an unauthenticated noise packet first; gateway must ignore it.
	_, _ = clientUDP.WriteToUDP([]byte("OIH1:00000000000000000000000000000000"), gwAddr)

	// Wait for gateway's authenticated punch packet.
	_ = clientUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 256)
	n, _, err := clientUDP.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("wait gateway punch: %v", err)
	}
	if string(buf[:n]) != "OIH1:"+dresp.GwToken {
		t.Fatalf("unexpected punch payload: %q", string(buf[:n]))
	}
	_ = clientUDP.SetReadDeadline(time.Time{})

	// Send our authenticated punch packet and read at least 1 confirm packet.
	_, _ = clientUDP.WriteToUDP([]byte("OIH1:"+clientTok), gwAddr)
	time.Sleep(100 * time.Millisecond)

	// Dial KCP on the same UDP6 socket (wrap clientUDP to drop trailing OIH1: confirm packets).
	kcpConn, err := kcp.NewConn(gwAddr.String(), nil, 10, 3, &punchFilterPacketConn{PacketConn: clientUDP})
	if err != nil {
		t.Fatalf("kcp.NewConn: %v", err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	clientDirectAuthAndVerifyYamux(t, kcpConn, clientTok, dresp.GwToken, gwSessCh)
}

func startDualPortMockUDPApi(t *testing.T, port2Delta int, port2Silent bool) int {
	t.Helper()
	// Find a port p such that both p and p+2 can be bound on 127.0.0.1.
	var pc1, pc2 *net.UDPConn
	var port1 int
	for tries := 0; tries < 30; tries++ {
		c1, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatal(err)
		}
		p1 := c1.LocalAddr().(*net.UDPAddr).Port
		if p1+2 > 65535 {
			c1.Close()
			continue
		}
		if port2Silent {
			pc1 = c1
			port1 = p1
			break
		}
		c2, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: p1 + 2})
		if err != nil {
			c1.Close()
			continue
		}
		pc1, pc2, port1 = c1, c2, p1
		break
	}
	if pc1 == nil {
		t.Fatal("failed to allocate dual UDP API ports")
	}
	t.Cleanup(func() {
		pc1.Close()
		if pc2 != nil {
			pc2.Close()
		}
	})

	go func() {
		buf := make([]byte, 256)
		for {
			_, from, err := pc1.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = pc1.WriteToUDP([]byte(from.String()), from)
		}
	}()
	if pc2 != nil {
		go func() {
			buf := make([]byte, 256)
			for {
				_, from, err := pc2.ReadFromUDP(buf)
				if err != nil {
					return
				}
				reported := fmt.Sprintf("%s:%d", from.IP.String(), from.Port+port2Delta)
				_, _ = pc2.WriteToUDP([]byte(reported), from)
			}
		}()
	}
	return port1
}

func TestDirectP2PUDPPunchTargetsAndProbe(t *testing.T) {
	// Linear port prediction capped at 24.
	targets := buildUDPPunchTargets(&DirectP2PRequest{
		Endpoints: []string{"203.0.113.10:40000", "192.168.1.5:40000"},
		NatType:   "sym_linear",
		NatStep:   2,
		PortSpan:  30,
	})
	if len(targets) != 24 {
		t.Fatalf("expected targets capped at 24, got %d", len(targets))
	}
	if targets[0].String() != "203.0.113.10:40000" || targets[2].String() != "203.0.113.10:40002" || targets[3].String() != "203.0.113.10:40004" {
		t.Fatalf("unexpected predicted targets: %v", targets[:4])
	}

	// Dual-port probe: sym_linear (delta=+3)
	pSym := startDualPortMockUDPApi(t, 3, false)
	u1, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer u1.Close()
	_, natType, natStep, err := probeDualPortUDP(u1, "127.0.0.1", pSym)
	if err != nil || natType != "sym_linear" || natStep != 3 {
		t.Fatalf("sym_linear probe = (%q, %d, %v)", natType, natStep, err)
	}

	// Dual-port probe: silent port 2 -> fast 350ms timeout -> unknown
	pSilent := startDualPortMockUDPApi(t, 0, true)
	start := time.Now()
	_, natType, natStep, err = probeDualPortUDP(u1, "127.0.0.1", pSilent)
	elapsed := time.Since(start)
	if err != nil || natType != "unknown" || natStep != 0 {
		t.Fatalf("silent port2 probe = (%q, %d, %v)", natType, natStep, err)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("port 2 timeout took too long: %v", elapsed)
	}
}

func TestDirectP2PUDPPunchEndToEnd(t *testing.T) {
	udpApiPort := startDualPortMockUDPApi(t, 0, false)
	tok := makeTestToken(t, 1, udpApiPort)
	gwSessCh := captureDirectSessions(t)

	clientUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()

	const clientTok = "22223333444455556666777788889999"
	jresp, dresp := callDirectP2P(t, tok, DirectP2PRequest{
		Mode:      "udp_punch",
		AuthToken: clientTok,
		Endpoints: []string{clientUDP.LocalAddr().String()},
		NatType:   "cone",
	})
	if jresp.Code != 0 || dresp.Mode != "udp_punch" || dresp.NatType != "cone" || len(dresp.Endpoints) == 0 {
		t.Fatalf("unexpected udp_punch response: %+v / %+v", jresp, dresp)
	}

	gwAddr, err := net.ResolveUDPAddr("udp4", dresp.Endpoints[0])
	if err != nil {
		t.Fatal(err)
	}

	_ = clientUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 256)
	n, _, err := clientUDP.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("wait gateway punch: %v", err)
	}
	if string(buf[:n]) != "OIH1:"+dresp.GwToken {
		t.Fatalf("unexpected punch payload: %q", string(buf[:n]))
	}
	_ = clientUDP.SetReadDeadline(time.Time{})

	_, _ = clientUDP.WriteToUDP([]byte("OIH1:"+clientTok), gwAddr)
	time.Sleep(100 * time.Millisecond)

	kcpConn, err := kcp.NewConn(gwAddr.String(), nil, 10, 3, &punchFilterPacketConn{PacketConn: clientUDP})
	if err != nil {
		t.Fatal(err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	clientDirectAuthAndVerifyYamux(t, kcpConn, clientTok, dresp.GwToken, gwSessCh)
}

func TestDirectP2PUDPBirthdayEndToEnd(t *testing.T) {
	udpApiPort := startDualPortMockUDPApi(t, 0, true)
	tok := makeTestToken(t, 1, udpApiPort)
	gwSessCh := captureDirectSessions(t)

	clientUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()

	const clientTok = "99998888777766665555444433332222"
	jresp, dresp := callDirectP2P(t, tok, DirectP2PRequest{
		Mode:      "udp_birthday",
		AuthToken: clientTok,
		Endpoints: []string{clientUDP.LocalAddr().String()},
	})
	if jresp.Code != 0 || dresp.Mode != "udp_birthday" || len(dresp.Endpoints) != 1 {
		t.Fatalf("unexpected udp_birthday response: %+v / %+v", jresp, dresp)
	}

	gwAddr, err := net.ResolveUDPAddr("udp4", dresp.Endpoints[0])
	if err != nil {
		t.Fatal(err)
	}

	// Send authenticated punch packet from client socket; gateway stops spraying, sends 2 confirm packets, and accepts KCP.
	_, _ = clientUDP.WriteToUDP([]byte("OIH1:"+clientTok), gwAddr)

	_ = clientUDP.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 256)
	gotConfirm := 0
	for gotConfirm < 2 {
		n, _, err := clientUDP.ReadFromUDP(buf)
		if err != nil {
			t.Fatalf("wait confirm packet #%d: %v", gotConfirm+1, err)
		}
		if string(buf[:n]) == "OIH1:"+dresp.GwToken {
			gotConfirm++
		}
	}
	_ = clientUDP.SetReadDeadline(time.Time{})

	kcpConn, err := kcp.NewConn(gwAddr.String(), nil, 10, 3, &punchFilterPacketConn{PacketConn: clientUDP})
	if err != nil {
		t.Fatal(err)
	}
	defer kcpConn.Close()
	nettool.SetYamuxConn(kcpConn)

	clientDirectAuthAndVerifyYamux(t, kcpConn, clientTok, dresp.GwToken, gwSessCh)
}

func TestDirectP2PTCPPunchEndToEnd(t *testing.T) {
	// Mock server TcpPort implementing §7.1.1 GetMyUDPPublicAddr TCP reflection.
	reflectLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reflectLn.Close()
	go func() {
		for {
			c, err := reflectLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				raw, err := msg.ReadMsg(conn)
				if err != nil {
					return
				}
				if _, ok := raw.(*models.GetMyUDPPublicAddr); !ok {
					return
				}
				ta := conn.RemoteAddr().(*net.TCPAddr)
				_ = msg.WriteMsg(conn, &net.UDPAddr{IP: ta.IP, Port: ta.Port})
			}(c)
		}
	}()

	tcpPort := reflectLn.Addr().(*net.TCPAddr).Port
	tok := makeTestToken(t, tcpPort, 1)
	gwSessCh := captureDirectSessions(t)

	// Client TCP4 listener for simultaneous punch.
	clientLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer clientLn.Close()

	const clientTok = "aabbccddeeff00112233445566778899"
	jresp, dresp := callDirectP2P(t, tok, DirectP2PRequest{
		Mode:      "tcp_punch",
		AuthToken: clientTok,
		Endpoints: []string{clientLn.Addr().String()},
	})
	if jresp.Code != 0 || dresp.Mode != "tcp_punch" || len(dresp.Endpoints) == 0 {
		t.Fatalf("unexpected tcp_punch response: %+v / %+v", jresp, dresp)
	}

	// Accept gateway's simultaneous dial (or dial gateway's listener — either direction works!).
	_ = clientLn.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
	conn, err := clientLn.Accept()
	if err != nil {
		// Fallback to dialing gateway's endpoint if accept raced.
		conn, err = net.DialTimeout("tcp4", dresp.Endpoints[0], 3*time.Second)
		if err != nil {
			t.Fatalf("tcp_punch failed both accept and dial: %v", err)
		}
	}
	defer conn.Close()

	clientDirectAuthAndVerifyYamux(t, conn, clientTok, dresp.GwToken, gwSessCh)
}
