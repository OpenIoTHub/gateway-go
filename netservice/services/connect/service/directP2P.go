package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/capability"
	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
	nettool "github.com/OpenIoTHub/utils/v2/net"
	"github.com/libp2p/go-yamux"
	"github.com/xtaci/kcp-go/v5"
)

const (
	directAuthTimeout      = 5 * time.Second
	directTCPAcceptTimeout = 5 * time.Second
	directPunchDuration    = 3500 * time.Millisecond
	directPunchInterval    = 100 * time.Millisecond
	directKCPAcceptTimeout = 5 * time.Second
	udpProbePort1Timeout   = 2 * time.Second
	udpProbePort2Timeout   = 350 * time.Millisecond
	udpPunchMaxTargets     = 24
	udpBirthdayRounds      = 3
	udpBirthdayPerRound    = 256
	udpBirthdayListenWait  = 4500 * time.Millisecond
	tcpPunchDuration       = 3500 * time.Millisecond
	tcpReflectTimeout      = 3 * time.Second
	punchPacketPrefix      = "OIH1:"
)

// OnDirectSession is called when DirectP2P finishes mutual authentication and establishes
// a yamux server session. Initialized by package handle to HandleSession.
var OnDirectSession func(session *yamux.Session, tokenStr string)

// Test hooks for local address enumeration.
var (
	localIPv4AddrsFn       = localNonLoopbackIPv4Addrs
	localGlobalIPv6AddrsFn = localGlobalUnicastIPv6Addrs
)

// DirectP2PRequest matches PROTOCOL.md §8.4 request JSON.
type DirectP2PRequest struct {
	Mode       string   `json:"Mode"`
	AuthToken  string   `json:"AuthToken"`
	Endpoints  []string `json:"Endpoints"`
	NatType    string   `json:"NatType"`
	NatStep    int      `json:"NatStep"`
	PortSpan   int      `json:"PortSpan"`
	SprayCount int      `json:"SprayCount"`
}

// DirectP2PResponse matches PROTOCOL.md §8.4 response JSON.
type DirectP2PResponse struct {
	Mode      string   `json:"Mode"`
	GwToken   string   `json:"GwToken"`
	Endpoints []string `json:"Endpoints"`
	NatType   string   `json:"NatType"`
	NatStep   int      `json:"NatStep"`
}

// DirectP2P handles NewService{Type: "DirectP2P"} without a server token.
func DirectP2P(stream net.Conn, svc *models.NewService) error {
	return DirectP2PWithToken(stream, svc, "")
}

// DirectP2PWithToken handles NewService{Type: "DirectP2P"} with the session's server token.
func DirectP2PWithToken(stream net.Conn, svc *models.NewService, tokenStr string) error {
	defer stream.Close()

	var req DirectP2PRequest
	if err := json.Unmarshal([]byte(svc.Config), &req); err != nil {
		return writeDirectP2PError(stream, "invalid DirectP2P config")
	}
	if req.AuthToken == "" {
		return writeDirectP2PError(stream, "missing AuthToken")
	}
	gwToken, err := generateDirectAuthToken()
	if err != nil {
		return writeDirectP2PError(stream, "failed to generate GwToken")
	}

	switch req.Mode {
	case "lan_tcp":
		return handleDirectLanTCP(stream, &req, gwToken, tokenStr)
	case "upnp_tcp":
		return handleDirectUPnPTCP(stream, &req, gwToken, tokenStr)
	case "ipv6_udp":
		return handleDirectIPv6UDP(stream, &req, gwToken, tokenStr)
	case "udp_punch":
		return handleDirectUDPPunch(stream, &req, gwToken, tokenStr)
	case "udp_birthday":
		return handleDirectUDPBirthday(stream, &req, gwToken, tokenStr)
	case "tcp_punch":
		return handleDirectTCPPunch(stream, &req, gwToken, tokenStr)
	default:
		return writeDirectP2PError(stream, "unsupported DirectP2P mode")
	}
}

func writeDirectP2PError(stream net.Conn, reason string) error {
	_ = msg.WriteMsg(stream, &models.JsonResponse{
		Code:   1,
		Msg:    "Failed",
		Result: reason,
	})
	return errors.New(reason)
}

func writeDirectP2POK(stream net.Conn, resp *DirectP2PResponse) error {
	if resp.Endpoints == nil {
		resp.Endpoints = []string{}
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return writeDirectP2PError(stream, "marshal response failed")
	}
	return msg.WriteMsg(stream, &models.JsonResponse{
		Code:   0,
		Msg:    "OK",
		Result: string(raw),
	})
}

func generateDirectAuthToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func constantTimeEqualBytes(a, b []byte) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

// gatewayDirectAuth executes PROTOCOL.md §8.4 mutual auth before upgrading to yamux:
// 1. Read DirectAuth(clientToken) and verify in constant time
// 2. Write DirectAuthOk(gwToken)
func gatewayDirectAuth(conn net.Conn, expectedClientToken, gwToken string) error {
	if err := conn.SetDeadline(time.Now().Add(directAuthTimeout)); err != nil {
		return err
	}
	rawMsg, err := msg.ReadMsg(conn)
	if err != nil {
		return fmt.Errorf("read DirectAuth: %w", err)
	}
	resp, ok := rawMsg.(*models.JsonResponse)
	if !ok || resp.Code != 0 || resp.Msg != "DirectAuth" || !constantTimeEqual(resp.Result, expectedClientToken) {
		return errors.New("DirectAuth verification failed")
	}
	if err := msg.WriteMsg(conn, &models.JsonResponse{
		Code:   0,
		Msg:    "DirectAuthOk",
		Result: gwToken,
	}); err != nil {
		return fmt.Errorf("write DirectAuthOk: %w", err)
	}
	return conn.SetDeadline(time.Time{})
}

func serveDirectYamux(conn net.Conn, tokenStr string) {
	session, err := yamux.Server(conn, yamux.DefaultConfig())
	if err != nil {
		log.Printf("DirectP2P yamux.Server failed: %v", err)
		conn.Close()
		return
	}
	defer session.Close()
	if OnDirectSession != nil {
		OnDirectSession(session, tokenStr)
	}
}

func recoverDirectP2P(mode string) {
	if r := recover(); r != nil {
		log.Printf("panic DirectP2P(%s): %+v", mode, r)
	}
}

// --- Mode 1: lan_tcp ---

func handleDirectLanTCP(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	ips := localIPv4AddrsFn()
	if len(ips) == 0 {
		return writeDirectP2PError(stream, "no local IPv4 address")
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return writeDirectP2PError(stream, "listen tcp4 failed: "+err.Error())
	}
	port := ln.Addr().(*net.TCPAddr).Port
	endpoints := make([]string, 0, len(ips))
	for _, ip := range ips {
		endpoints = append(endpoints, net.JoinHostPort(ip, strconv.Itoa(port)))
	}

	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "lan_tcp",
		GwToken:   gwToken,
		Endpoints: endpoints,
		NatType:   "",
		NatStep:   0,
	}); err != nil {
		ln.Close()
		return err
	}

	go func() {
		defer recoverDirectP2P("lan_tcp")
		_ = ln.SetDeadline(time.Now().Add(directTCPAcceptTimeout))
		conn, err := ln.Accept()
		// Close listener immediately after accepting one connection or timing out.
		ln.Close()
		if err != nil {
			return
		}
		defer conn.Close()
		if err := gatewayDirectAuth(conn, req.AuthToken, gwToken); err != nil {
			log.Printf("DirectP2P lan_tcp auth failed: %v", err)
			return
		}
		serveDirectYamux(conn, tokenStr)
	}()
	return nil
}

// --- Mode 2: upnp_tcp ---

func handleDirectUPnPTCP(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return writeDirectP2PError(stream, "listen tcp4 failed: "+err.Error())
	}
	localPort := ln.Addr().(*net.TCPAddr).Port

	extIP, extPort, cleanup, err := portMapperFn(localPort)
	if err != nil {
		ln.Close()
		return writeDirectP2PError(stream, "port mapping failed: "+err.Error())
	}
	if cleanup == nil {
		cleanup = func() {}
	}

	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "upnp_tcp",
		GwToken:   gwToken,
		Endpoints: []string{net.JoinHostPort(extIP, strconv.Itoa(extPort))},
		NatType:   "",
		NatStep:   0,
	}); err != nil {
		ln.Close()
		cleanup()
		return err
	}

	go func() {
		defer recoverDirectP2P("upnp_tcp")
		_ = ln.SetDeadline(time.Now().Add(directTCPAcceptTimeout))
		conn, err := ln.Accept()
		// Immediately close listener and delete port mapping on accept or timeout!
		ln.Close()
		cleanup()
		if err != nil {
			return
		}
		defer conn.Close()
		if err := gatewayDirectAuth(conn, req.AuthToken, gwToken); err != nil {
			log.Printf("DirectP2P upnp_tcp auth failed: %v", err)
			return
		}
		serveDirectYamux(conn, tokenStr)
	}()
	return nil
}

// --- Mode 3: ipv6_udp ---

func handleDirectIPv6UDP(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	if !capability.Enabled(capability.IPv6) {
		return writeDirectP2PError(stream, "ipv6 capability disabled")
	}
	v6Addrs := localGlobalIPv6AddrsFn()
	if len(v6Addrs) == 0 {
		return writeDirectP2PError(stream, "no global IPv6 address")
	}
	targets := parseUDPTargets(req.Endpoints, true)
	if len(targets) == 0 {
		return writeDirectP2PError(stream, "no valid IPv6 peer endpoints")
	}

	udpConn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6unspecified, Port: 0})
	if err != nil {
		return writeDirectP2PError(stream, "listen udp6 failed: "+err.Error())
	}
	localPort := udpConn.LocalAddr().(*net.UDPAddr).Port
	endpoints := make([]string, 0, len(v6Addrs))
	for _, ip := range v6Addrs {
		endpoints = append(endpoints, net.JoinHostPort(ip, strconv.Itoa(localPort)))
	}

	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "ipv6_udp",
		GwToken:   gwToken,
		Endpoints: endpoints,
		NatType:   "",
		NatStep:   0,
	}); err != nil {
		udpConn.Close()
		return err
	}

	go func() {
		defer recoverDirectP2P("ipv6_udp")
		defer udpConn.Close()
		peerAddr, ok := runAuthenticatedUDPPunch(udpConn, targets, req.AuthToken, gwToken, 3)
		if !ok {
			return
		}
		acceptKCPAndServe(udpConn, peerAddr, req.AuthToken, gwToken, tokenStr)
	}()
	return nil
}

// --- Mode 4: udp_punch ---

func handleDirectUDPPunch(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	token, err := decodeDirectToken(tokenStr)
	if err != nil || token.Host == "" || token.UDPApiPort <= 0 {
		return writeDirectP2PError(stream, "missing server token for udp_punch")
	}
	targets := buildUDPPunchTargets(req)
	if len(targets) == 0 {
		return writeDirectP2PError(stream, "no valid IPv4 peer endpoints")
	}

	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return writeDirectP2PError(stream, "listen udp4 failed: "+err.Error())
	}
	localPort := udpConn.LocalAddr().(*net.UDPAddr).Port

	extAddr, natType, natStep, err := probeDualPortUDP(udpConn, token.Host, token.UDPApiPort)
	if err != nil {
		udpConn.Close()
		return writeDirectP2PError(stream, "udp nat probe failed: "+err.Error())
	}

	endpoints := buildGatewayIPv4Endpoints(extAddr, localPort)
	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "udp_punch",
		GwToken:   gwToken,
		Endpoints: endpoints,
		NatType:   natType,
		NatStep:   natStep,
	}); err != nil {
		udpConn.Close()
		return err
	}

	go func() {
		defer recoverDirectP2P("udp_punch")
		defer udpConn.Close()
		peerAddr, ok := runAuthenticatedUDPPunch(udpConn, targets, req.AuthToken, gwToken, 3)
		if !ok {
			return
		}
		acceptKCPAndServe(udpConn, peerAddr, req.AuthToken, gwToken, tokenStr)
	}()
	return nil
}

// --- Mode 5: udp_birthday ---

func handleDirectUDPBirthday(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	token, err := decodeDirectToken(tokenStr)
	if err != nil || token.Host == "" || token.UDPApiPort <= 0 {
		return writeDirectP2PError(stream, "missing server token for udp_birthday")
	}
	explicitTargets := parseUDPTargets(req.Endpoints, false)
	peerIP := extractFirstIPv4(req.Endpoints)
	if peerIP == nil {
		return writeDirectP2PError(stream, "no valid IPv4 peer IP for udp_birthday")
	}

	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return writeDirectP2PError(stream, "listen udp4 failed: "+err.Error())
	}

	extAddr, err := probeSinglePortUDP(udpConn, token.Host, token.UDPApiPort, udpProbePort1Timeout)
	if err != nil {
		udpConn.Close()
		return writeDirectP2PError(stream, "udp external probe failed: "+err.Error())
	}

	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "udp_birthday",
		GwToken:   gwToken,
		Endpoints: []string{net.JoinHostPort(extAddr.IP.String(), strconv.Itoa(extAddr.Port))},
		NatType:   "unknown",
		NatStep:   0,
	}); err != nil {
		udpConn.Close()
		return err
	}

	go func() {
		defer recoverDirectP2P("udp_birthday")
		defer udpConn.Close()
		peerAddr, ok := runUDPBirthdaySpray(udpConn, peerIP, explicitTargets, req.AuthToken, gwToken)
		if !ok {
			return
		}
		acceptKCPAndServe(udpConn, peerAddr, req.AuthToken, gwToken, tokenStr)
	}()
	return nil
}

// --- Mode 6: tcp_punch ---

func handleDirectTCPPunch(stream net.Conn, req *DirectP2PRequest, gwToken, tokenStr string) error {
	token, err := decodeDirectToken(tokenStr)
	if err != nil || token.Host == "" || token.TcpPort <= 0 {
		return writeDirectP2PError(stream, "missing server token for tcp_punch")
	}
	targets := parseTCPv4Targets(req.Endpoints)
	if len(targets) == 0 {
		return writeDirectP2PError(stream, "no valid IPv4 peer endpoints for tcp_punch")
	}

	extAddr, localPort, err := reflectExternalTCPAddr(token.Host, token.TcpPort)
	if err != nil {
		return writeDirectP2PError(stream, "tcp reflect failed: "+err.Error())
	}

	lc := net.ListenConfig{Control: reuseAddrPortControl}
	ln, err := lc.Listen(context.Background(), "tcp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(localPort)))
	if err != nil {
		// Some platforms disallow bind right after TIME_WAIT; proceed with simultaneous dial.
		ln = nil
	}

	endpoints := buildGatewayIPv4Endpoints(extAddr, localPort)
	if err := writeDirectP2POK(stream, &DirectP2PResponse{
		Mode:      "tcp_punch",
		GwToken:   gwToken,
		Endpoints: endpoints,
		NatType:   "",
		NatStep:   0,
	}); err != nil {
		if ln != nil {
			ln.Close()
		}
		return err
	}

	go func() {
		defer recoverDirectP2P("tcp_punch")
		runTCPPunchAndServe(ln, localPort, targets, req.AuthToken, gwToken, tokenStr)
	}()
	return nil
}

// --- UDP NAT probing helpers ---

func probeSinglePortUDP(conn *net.UDPConn, host string, port int, timeout time.Duration) (*net.UDPAddr, error) {
	raddr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	defer conn.SetDeadline(time.Time{})

	deadline := time.Now().Add(timeout)
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := conn.WriteToUDP([]byte("getIpPort"), raddr); err != nil {
		return nil, err
	}
	buf := make([]byte, 256)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return nil, err
		}
		// Ensure the reply came from the expected probe port (avoid stale packets).
		if from != nil && from.Port != raddr.Port {
			continue
		}
		addr, err := parseIPPortUDPAddr(strings.TrimSpace(string(buf[:n])))
		if err != nil {
			continue
		}
		return addr, nil
	}
}

func probeDualPortUDP(conn *net.UDPConn, host string, apiPort int) (extAddr *net.UDPAddr, natType string, natStep int, err error) {
	ext1, err := probeSinglePortUDP(conn, host, apiPort, udpProbePort1Timeout)
	if err != nil {
		return nil, "unknown", 0, err
	}
	ext2, err := probeSinglePortUDP(conn, host, apiPort+2, udpProbePort2Timeout)
	if err != nil {
		return ext1, "unknown", 0, nil
	}
	if !ext2.IP.Equal(ext1.IP) {
		return ext1, "sym_random", 0, nil
	}
	if ext2.Port == ext1.Port {
		return ext1, "cone", 0, nil
	}
	diff := ext2.Port - ext1.Port
	if diff >= -64 && diff <= 64 {
		return ext1, "sym_linear", diff, nil
	}
	return ext1, "sym_random", 0, nil
}

func parseIPPortUDPAddr(s string) (*net.UDPAddr, error) {
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, fmt.Errorf("invalid IP %q", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %q", portStr)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

// --- Target list helpers ---

func buildUDPPunchTargets(req *DirectP2PRequest) []*net.UDPAddr {
	targets := parseUDPTargets(req.Endpoints, false)
	seen := make(map[string]struct{}, udpPunchMaxTargets)
	for _, t := range targets {
		seen[t.String()] = struct{}{}
	}
	if len(targets) > 0 && (req.NatType == "sym_linear" || req.NatStep != 0) {
		base := targets[0]
		step := req.NatStep
		if step == 0 {
			step = 1
		}
		span := req.PortSpan
		if span <= 0 {
			span = 16
		}
		for k := 1; k <= span && len(targets) < udpPunchMaxTargets; k++ {
			p := base.Port + k*step
			if p < 1 || p > 65535 {
				continue
			}
			cand := &net.UDPAddr{IP: base.IP, Port: p}
			key := cand.String()
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			targets = append(targets, cand)
		}
	}
	if len(targets) > udpPunchMaxTargets {
		targets = targets[:udpPunchMaxTargets]
	}
	return targets
}

func parseUDPTargets(endpoints []string, ipv6 bool) []*net.UDPAddr {
	seen := make(map[string]struct{}, len(endpoints))
	out := make([]*net.UDPAddr, 0, len(endpoints))
	for _, ep := range endpoints {
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(ep))
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		if ip == nil {
			continue
		}
		if ipv6 {
			if ip.To4() != nil {
				continue
			}
		} else {
			ip4 := ip.To4()
			if ip4 == nil {
				continue
			}
			ip = ip4
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		addr := &net.UDPAddr{IP: ip, Port: port}
		key := addr.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func extractFirstIPv4(endpoints []string) net.IP {
	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		if host, _, err := net.SplitHostPort(ep); err == nil {
			if ip4 := net.ParseIP(host).To4(); ip4 != nil {
				return ip4
			}
		} else if ip4 := net.ParseIP(ep).To4(); ip4 != nil {
			return ip4
		}
	}
	return nil
}

func parseTCPv4Targets(endpoints []string) []string {
	seen := make(map[string]struct{}, len(endpoints))
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(ep))
		if err != nil {
			continue
		}
		ip4 := net.ParseIP(host).To4()
		if ip4 == nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		canon := net.JoinHostPort(ip4.String(), strconv.Itoa(port))
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}
	return out
}

func buildGatewayIPv4Endpoints(extAddr *net.UDPAddr, localPort int) []string {
	seen := make(map[string]struct{}, 4)
	endpoints := make([]string, 0, 4)
	if extAddr != nil && extAddr.IP != nil && extAddr.Port > 0 {
		ep := net.JoinHostPort(extAddr.IP.String(), strconv.Itoa(extAddr.Port))
		seen[ep] = struct{}{}
		endpoints = append(endpoints, ep)
	}
	for _, ip := range localIPv4AddrsFn() {
		ep := net.JoinHostPort(ip, strconv.Itoa(localPort))
		if _, dup := seen[ep]; dup {
			continue
		}
		seen[ep] = struct{}{}
		endpoints = append(endpoints, ep)
	}
	return endpoints
}

// --- Authenticated UDP Punch & Birthday Spray ---

func runAuthenticatedUDPPunch(udpConn *net.UDPConn, targets []*net.UDPAddr, clientToken, gwToken string, confirmCount int) (*net.UDPAddr, bool) {
	expected := []byte(punchPacketPrefix + clientToken)
	outgoing := []byte(punchPacketPrefix + gwToken)

	stopSend := make(chan struct{})
	var sendWG sync.WaitGroup
	sendWG.Add(1)
	go func() {
		defer sendWG.Done()
		sendOnce := func() {
			for _, t := range targets {
				_, _ = udpConn.WriteToUDP(outgoing, t)
			}
		}
		sendOnce()
		ticker := time.NewTicker(directPunchInterval)
		defer ticker.Stop()
		deadline := time.NewTimer(directPunchDuration)
		defer deadline.Stop()
		for {
			select {
			case <-stopSend:
				return
			case <-deadline.C:
				return
			case <-ticker.C:
				sendOnce()
			}
		}
	}()

	_ = udpConn.SetReadDeadline(time.Now().Add(directPunchDuration))
	buf := make([]byte, 2048)
	var peerAddr *net.UDPAddr
	for {
		n, from, err := udpConn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if constantTimeEqualBytes(buf[:n], expected) {
			peerAddr = from
			break
		}
	}
	close(stopSend)
	sendWG.Wait()
	_ = udpConn.SetReadDeadline(time.Time{})

	if peerAddr == nil {
		return nil, false
	}
	for i := 0; i < confirmCount; i++ {
		_, _ = udpConn.WriteToUDP(outgoing, peerAddr)
		if i+1 < confirmCount {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return peerAddr, true
}

func runUDPBirthdaySpray(udpConn *net.UDPConn, peerIP net.IP, explicitTargets []*net.UDPAddr, clientToken, gwToken string) (*net.UDPAddr, bool) {
	expected := []byte(punchPacketPrefix + clientToken)
	outgoing := []byte(punchPacketPrefix + gwToken)

	stopSpray := make(chan struct{})
	var sprayWG sync.WaitGroup
	sprayWG.Add(1)
	go func() {
		defer sprayWG.Done()
		var randBuf [2]byte
		for round := 0; round < udpBirthdayRounds; round++ {
			for _, t := range explicitTargets {
				_, _ = udpConn.WriteToUDP(outgoing, t)
			}
			used := make(map[int]struct{}, udpBirthdayPerRound)
			for i := 0; i < udpBirthdayPerRound; i++ {
				select {
				case <-stopSpray:
					return
				default:
				}
				port := randomHighPort(&randBuf, used)
				_, _ = udpConn.WriteToUDP(outgoing, &net.UDPAddr{IP: peerIP, Port: port})
				// Pace in small batches so router NAT tables and buffers are not overrun.
				if (i+1)%16 == 0 {
					select {
					case <-stopSpray:
						return
					case <-time.After(8 * time.Millisecond):
					}
				}
			}
			if round+1 < udpBirthdayRounds {
				select {
				case <-stopSpray:
					return
				case <-time.After(150 * time.Millisecond):
				}
			}
		}
	}()

	_ = udpConn.SetReadDeadline(time.Now().Add(udpBirthdayListenWait))
	buf := make([]byte, 2048)
	var peerAddr *net.UDPAddr
	for {
		n, from, err := udpConn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if constantTimeEqualBytes(buf[:n], expected) {
			peerAddr = from
			break
		}
	}
	close(stopSpray)
	sprayWG.Wait()
	_ = udpConn.SetReadDeadline(time.Time{})

	if peerAddr == nil {
		return nil, false
	}
	// Send 2 confirm packets on hit per PROTOCOL.md / spec.
	for i := 0; i < 2; i++ {
		_, _ = udpConn.WriteToUDP(outgoing, peerAddr)
		if i == 0 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return peerAddr, true
}

func randomHighPort(buf *[2]byte, used map[int]struct{}) int {
	for tries := 0; tries < 8; tries++ {
		_, _ = rand.Read(buf[:])
		p := 1024 + int(binary.BigEndian.Uint16(buf[:]))%(65535-1024+1)
		if _, dup := used[p]; !dup {
			used[p] = struct{}{}
			return p
		}
	}
	_, _ = rand.Read(buf[:])
	return 1024 + int(binary.BigEndian.Uint16(buf[:]))%(65535-1024+1)
}

// punchFilterPacketConn drops trailing OIH1: punch/confirm datagrams and packets
// from non-authenticated peers so kcp-go never spawns a bogus session with conv="OIH1".
type punchFilterPacketConn struct {
	net.PacketConn
	allowedPeer *net.UDPAddr
}

func (c *punchFilterPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(p)
		if err != nil {
			return n, addr, err
		}
		if n >= len(punchPacketPrefix) && string(p[:len(punchPacketPrefix)]) == punchPacketPrefix {
			continue
		}
		if c.allowedPeer != nil {
			ua, ok := addr.(*net.UDPAddr)
			if !ok || !ua.IP.Equal(c.allowedPeer.IP) || ua.Port != c.allowedPeer.Port {
				continue
			}
		}
		return n, addr, nil
	}
}

func acceptKCPAndServe(udpConn *net.UDPConn, peerAddr *net.UDPAddr, clientToken, gwToken, tokenStr string) {
	filtered := &punchFilterPacketConn{
		PacketConn:  udpConn,
		allowedPeer: peerAddr,
	}
	kcplis, err := kcp.ServeConn(nil, 10, 3, filtered)
	if err != nil {
		log.Printf("DirectP2P kcp.ServeConn failed: %v", err)
		return
	}
	defer kcplis.Close()

	if err := kcplis.SetDeadline(time.Now().Add(directKCPAcceptTimeout)); err != nil {
		return
	}
	kcpconn, err := kcplis.AcceptKCP()
	if err != nil {
		return
	}
	defer kcpconn.Close()
	_ = kcplis.SetDeadline(time.Time{})

	nettool.SetYamuxConn(kcpconn)
	if err := gatewayDirectAuth(kcpconn, clientToken, gwToken); err != nil {
		log.Printf("DirectP2P KCP auth failed: %v", err)
		return
	}
	serveDirectYamux(kcpconn, tokenStr)
}

// --- TCP Punch helpers ---

func reflectExternalTCPAddr(host string, tcpPort int) (*net.UDPAddr, int, error) {
	dialer := net.Dialer{
		LocalAddr: &net.TCPAddr{IP: net.IPv4zero, Port: 0},
		Control:   reuseAddrPortControl,
		Timeout:   tcpReflectTimeout,
	}
	conn, err := dialer.Dial("tcp4", net.JoinHostPort(host, strconv.Itoa(tcpPort)))
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()

	localPort := conn.LocalAddr().(*net.TCPAddr).Port
	_ = conn.SetDeadline(time.Now().Add(tcpReflectTimeout))
	if err := msg.WriteMsg(conn, &models.GetMyUDPPublicAddr{}); err != nil {
		return nil, 0, err
	}
	rawMsg, err := msg.ReadMsg(conn)
	if err != nil {
		return nil, 0, err
	}
	extAddr, ok := rawMsg.(*net.UDPAddr)
	if !ok || extAddr.IP == nil || extAddr.Port <= 0 {
		return nil, 0, errors.New("invalid TCP reflect response")
	}
	return extAddr, localPort, nil
}

func runTCPPunchAndServe(ln net.Listener, localPort int, targets []string, clientToken, gwToken, tokenStr string) {
	ctx, cancel := context.WithTimeout(context.Background(), tcpPunchDuration)
	defer cancel()
	if ln != nil {
		defer ln.Close()
	}

	var authWon atomic.Bool
	winnerCh := make(chan net.Conn, 1)

	tryAuth := func(conn net.Conn) {
		if authWon.Load() {
			conn.Close()
			return
		}
		if err := conn.SetDeadline(time.Now().Add(directAuthTimeout)); err != nil {
			conn.Close()
			return
		}
		rawMsg, err := msg.ReadMsg(conn)
		if err != nil {
			conn.Close()
			return
		}
		resp, ok := rawMsg.(*models.JsonResponse)
		if !ok || resp.Code != 0 || resp.Msg != "DirectAuth" || !constantTimeEqual(resp.Result, clientToken) {
			conn.Close()
			return
		}
		if !authWon.CompareAndSwap(false, true) {
			conn.Close()
			return
		}
		if err := msg.WriteMsg(conn, &models.JsonResponse{
			Code:   0,
			Msg:    "DirectAuthOk",
			Result: gwToken,
		}); err != nil {
			conn.Close()
			return
		}
		if err := conn.SetDeadline(time.Time{}); err != nil {
			conn.Close()
			return
		}
		winnerCh <- conn
	}

	// Listener accept goroutine
	if ln != nil {
		go func() {
			if tl, ok := ln.(*net.TCPListener); ok {
				_ = tl.SetDeadline(time.Now().Add(tcpPunchDuration))
			}
			for ctx.Err() == nil && !authWon.Load() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go tryAuth(conn)
			}
		}()
	}

	// Simultaneous dial goroutines with SO_REUSEADDR / SO_REUSEPORT
	for _, target := range targets {
		target := target
		go func() {
			dialer := net.Dialer{
				LocalAddr: &net.TCPAddr{IP: net.IPv4zero, Port: localPort},
				Control:   reuseAddrPortControl,
				Timeout:   1200 * time.Millisecond,
			}
			for ctx.Err() == nil && !authWon.Load() {
				conn, err := dialer.DialContext(ctx, "tcp4", target)
				if err == nil {
					go tryAuth(conn)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(150 * time.Millisecond):
				}
			}
		}()
	}

	var conn net.Conn
	select {
	case conn = <-winnerCh:
	case <-ctx.Done():
		// Check once more if a winner raced with timeout.
		select {
		case conn = <-winnerCh:
		default:
		}
	}
	cancel()
	if ln != nil {
		ln.Close()
	}
	if conn == nil {
		return
	}
	defer conn.Close()
	serveDirectYamux(conn, tokenStr)
}

// --- Local network interface helpers ---

func decodeDirectToken(tokenStr string) (*models.TokenClaims, error) {
	if tokenStr == "" {
		return nil, errors.New("empty token")
	}
	return models.DecodeUnverifiedToken(tokenStr)
}

func localNonLoopbackIPv4Addrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() {
				continue
			}
			s := ip4.String()
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func localGlobalUnicastIPv6Addrs() []string {
	if override, ok := os.LookupEnv("OIH_PUBLIC_IPV6"); ok {
		ip := net.ParseIP(strings.TrimSpace(override))
		if ip == nil || ip.To4() != nil {
			return nil
		}
		return []string{ip.String()}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.To4() != nil || len(ip) != net.IPv6len {
				continue
			}
			// Global unicast IPv6: 2000::/3
			if (ip[0] & 0xe0) != 0x20 {
				continue
			}
			s := ip.String()
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}
