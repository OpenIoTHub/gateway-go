package service

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	upnpLeaseSeconds = 300
	natPMPPort       = 5351
	ssdpMulticast    = "239.255.255.250:1900"
)

// portMapperFn is overridable in tests.
var portMapperFn = mapTCPPort

func mapTCPPort(localPort int) (extIP string, extPort int, cleanup func(), err error) {
	localIP, gwIP := outboundIPv4AndGateway()
	if gwIP != nil {
		gwAddr := &net.UDPAddr{IP: gwIP, Port: natPMPPort}
		if ip, port, del, e := natpmpMapTCPAddr(gwAddr, localPort, upnpLeaseSeconds); e == nil {
			return ip, port, del, nil
		}
		if localIP != nil {
			if ip, port, del, e := pcpMapTCPAddr(gwAddr, localIP, localPort, upnpLeaseSeconds); e == nil {
				return ip, port, del, nil
			}
		}
	}
	return upnpMapTCP(localIP, localPort, upnpLeaseSeconds)
}

func outboundIPv4AndGateway() (localIP, gwIP net.IP) {
	conn, err := net.DialTimeout("udp4", "8.8.8.8:80", 300*time.Millisecond)
	if err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
			localIP = ua.IP.To4()
		}
		conn.Close()
	}
	if localIP == nil {
		for _, ip := range localIPv4AddrsFn() {
			if p := net.ParseIP(ip).To4(); p != nil {
				localIP = p
				break
			}
		}
	}
	if gw := linuxDefaultGatewayIPv4(); gw != nil {
		return localIP, gw
	}
	// Fallback heuristic on non-Linux hosts: x.y.z.1 on the outbound /24 subnet.
	if localIP != nil {
		gw := make(net.IP, 4)
		copy(gw, localIP)
		gw[3] = 1
		if !gw.Equal(localIP) {
			return localIP, gw
		}
	}
	return localIP, nil
}

func linuxDefaultGatewayIPv4() net.IP {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return nil
	}
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		if fields[1] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(fields[2])
		if err != nil || len(b) != 4 {
			continue
		}
		// /proc/net/route stores IPv4 gateway in host (little-endian on x86/arm64) order.
		ip := net.IPv4(b[3], b[2], b[1], b[0]).To4()
		if ip != nil && !ip.IsUnspecified() {
			return ip
		}
	}
	return nil
}

// natpmpMapTCPAddr requests external IP and a TCP port mapping via NAT-PMP (RFC 6886).
func natpmpMapTCPAddr(gwAddr *net.UDPAddr, internalPort int, lifetimeSec uint32) (string, int, func(), error) {
	conn, err := net.DialUDP("udp4", nil, gwAddr)
	if err != nil {
		return "", 0, nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(450 * time.Millisecond))

	// 1. External address request: [ver=0, opcode=0]
	if _, err := conn.Write([]byte{0, 0}); err != nil {
		return "", 0, nil, err
	}
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil || n < 12 || buf[0] != 0 || buf[1] != 128 {
		return "", 0, nil, errors.New("nat-pmp external addr failed")
	}
	if binary.BigEndian.Uint16(buf[2:4]) != 0 {
		return "", 0, nil, fmt.Errorf("nat-pmp external addr result=%d", binary.BigEndian.Uint16(buf[2:4]))
	}
	extIP := net.IPv4(buf[8], buf[9], buf[10], buf[11]).String()

	// 2. TCP mapping request: [ver=0, opcode=2, 0, 0, intPort(2), extPort(2), lifetime(4)]
	var req [12]byte
	req[0] = 0
	req[1] = 2 // TCP
	binary.BigEndian.PutUint16(req[4:6], uint16(internalPort))
	binary.BigEndian.PutUint16(req[6:8], uint16(internalPort))
	binary.BigEndian.PutUint32(req[8:12], lifetimeSec)

	_ = conn.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := conn.Write(req[:]); err != nil {
		return "", 0, nil, err
	}
	n, err = conn.Read(buf)
	if err != nil || n < 16 || buf[0] != 0 || buf[1] != 130 {
		return "", 0, nil, errors.New("nat-pmp map tcp failed")
	}
	if binary.BigEndian.Uint16(buf[2:4]) != 0 {
		return "", 0, nil, fmt.Errorf("nat-pmp map tcp result=%d", binary.BigEndian.Uint16(buf[2:4]))
	}
	extPort := int(binary.BigEndian.Uint16(buf[10:12]))
	if extPort <= 0 {
		return "", 0, nil, errors.New("nat-pmp returned port 0")
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			c, err := net.DialUDP("udp4", nil, gwAddr)
			if err != nil {
				return
			}
			defer c.Close()
			var del [12]byte
			del[0] = 0
			del[1] = 2
			binary.BigEndian.PutUint16(del[4:6], uint16(internalPort))
			_ = c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			_, _ = c.Write(del[:])
		})
	}
	return extIP, extPort, cleanup, nil
}

// pcpMapTCPAddr requests a TCP port mapping via PCP (RFC 6887).
func pcpMapTCPAddr(gwAddr *net.UDPAddr, localIP net.IP, internalPort int, lifetimeSec uint32) (string, int, func(), error) {
	ip4 := localIP.To4()
	if ip4 == nil {
		return "", 0, nil, errors.New("pcp requires IPv4 local address")
	}
	conn, err := net.DialUDP("udp4", nil, gwAddr)
	if err != nil {
		return "", 0, nil, err
	}
	defer conn.Close()

	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", 0, nil, err
	}

	buildReq := func(extPort uint16, lifetime uint32) [60]byte {
		var req [60]byte
		req[0] = 2 // PCP version 2
		req[1] = 1 // MAP opcode
		binary.BigEndian.PutUint32(req[4:8], lifetime)
		// Client IPv4-mapped IPv6 address (bytes 8..23)
		req[18] = 0xff
		req[19] = 0xff
		copy(req[20:24], ip4)
		// MAP payload (bytes 24..59)
		copy(req[24:36], nonce[:])
		req[36] = 6 // TCP
		binary.BigEndian.PutUint16(req[40:42], uint16(internalPort))
		binary.BigEndian.PutUint16(req[42:44], extPort)
		// Suggested external IP: ::ffff:0.0.0.0
		req[54] = 0xff
		req[55] = 0xff
		return req
	}

	req := buildReq(uint16(internalPort), lifetimeSec)
	_ = conn.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := conn.Write(req[:]); err != nil {
		return "", 0, nil, err
	}
	buf := make([]byte, 128)
	n, err := conn.Read(buf)
	if err != nil || n < 60 || buf[0] != 2 || buf[1] != 0x81 || buf[3] != 0 {
		return "", 0, nil, errors.New("pcp map tcp failed")
	}
	if !bytes.Equal(buf[24:36], nonce[:]) {
		return "", 0, nil, errors.New("pcp nonce mismatch")
	}
	extPort := int(binary.BigEndian.Uint16(buf[42:44]))
	assignedIP := net.IP(buf[44:60])
	extIP4 := assignedIP.To4()
	if extIP4 == nil || extIP4.IsUnspecified() || extPort <= 0 {
		return "", 0, nil, errors.New("pcp invalid assigned endpoint")
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			c, err := net.DialUDP("udp4", nil, gwAddr)
			if err != nil {
				return
			}
			defer c.Close()
			del := buildReq(0, 0)
			_ = c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			_, _ = c.Write(del[:])
		})
	}
	return extIP4.String(), extPort, cleanup, nil
}

func upnpMapTCP(localIP net.IP, internalPort int, lifetimeSec int) (string, int, func(), error) {
	if localIP == nil {
		return "", 0, nil, errors.New("upnp: no local IPv4 address")
	}
	controlURL, serviceType, err := discoverUPnPControlURL(1200 * time.Millisecond)
	if err != nil {
		return "", 0, nil, err
	}
	return upnpMapTCPFromControlURL(controlURL, serviceType, localIP.String(), internalPort, lifetimeSec)
}

func discoverUPnPControlURL(timeout time.Duration) (controlURL, serviceType string, err error) {
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return "", "", err
	}
	defer pc.Close()

	dst, err := net.ResolveUDPAddr("udp4", ssdpMulticast)
	if err != nil {
		return "", "", err
	}
	targets := []string{
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	}
	for _, st := range targets {
		msg := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: %s\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n", ssdpMulticast, st)
		_, _ = pc.WriteToUDP([]byte(msg), dst)
	}

	_ = pc.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 4096)
	seen := make(map[string]struct{})
	for {
		n, _, err := pc.ReadFromUDP(buf)
		if err != nil {
			break
		}
		loc := parseSSDPHeader(string(buf[:n]), "LOCATION")
		if loc == "" {
			continue
		}
		if _, dup := seen[loc]; dup {
			continue
		}
		seen[loc] = struct{}{}
		ctrl, svcType, err := fetchUPnPControlURL(loc)
		if err == nil && ctrl != "" {
			return ctrl, svcType, nil
		}
	}
	return "", "", errors.New("upnp igd not found")
}

func parseSSDPHeader(resp, header string) string {
	prefix := strings.ToLower(header) + ":"
	for _, line := range strings.Split(resp, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(line), prefix) {
			return strings.TrimSpace(line[len(prefix):])
		}
	}
	return ""
}

type upnpRootDesc struct {
	Device upnpDevice `xml:"device"`
}

type upnpDevice struct {
	Services []upnpService `xml:"serviceList>service"`
	Devices  []upnpDevice  `xml:"deviceList>device"`
}

type upnpService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func findWANService(dev *upnpDevice) (controlURL, serviceType string, ok bool) {
	for _, s := range dev.Services {
		switch s.ServiceType {
		case "urn:schemas-upnp-org:service:WANIPConnection:1",
			"urn:schemas-upnp-org:service:WANIPConnection:2",
			"urn:schemas-upnp-org:service:WANPPPConnection:1":
			if s.ControlURL != "" {
				return s.ControlURL, s.ServiceType, true
			}
		}
	}
	for i := range dev.Devices {
		if c, st, found := findWANService(&dev.Devices[i]); found {
			return c, st, true
		}
	}
	return "", "", false
}

func newDirectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
}

func fetchUPnPControlURL(location string) (string, string, error) {
	client := newDirectHTTPClient(1500 * time.Millisecond)
	resp, err := client.Get(location)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", "", err
	}
	var root upnpRootDesc
	if err := xml.Unmarshal(body, &root); err != nil {
		return "", "", err
	}
	relURL, svcType, ok := findWANService(&root.Device)
	if !ok {
		return "", "", errors.New("WANIPConnection service not found")
	}
	base, err := url.Parse(location)
	if err != nil {
		return "", "", err
	}
	ref, err := url.Parse(relURL)
	if err != nil {
		return "", "", err
	}
	return base.ResolveReference(ref).String(), svcType, nil
}

func upnpSOAPCall(controlURL, serviceType, action, bodyXML string) ([]byte, error) {
	envelope := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body>
</s:Envelope>`, action, serviceType, bodyXML, action)

	req, err := http.NewRequest(http.MethodPost, controlURL, strings.NewReader(envelope))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", fmt.Sprintf(`"%s#%s"`, serviceType, action))

	client := newDirectHTTPClient(1500 * time.Millisecond)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upnp %s HTTP %d", action, resp.StatusCode)
	}
	return data, nil
}

func extractXMLElement(data []byte, tagName string) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, tagName) {
			var val string
			if err := dec.DecodeElement(&val, &se); err == nil {
				return strings.TrimSpace(val)
			}
		}
	}
}

func upnpMapTCPFromControlURL(controlURL, serviceType, localIP string, internalPort int, lifetimeSec int) (string, int, func(), error) {
	extResp, err := upnpSOAPCall(controlURL, serviceType, "GetExternalIPAddress", "")
	if err != nil {
		return "", 0, nil, err
	}
	extIPStr := extractXMLElement(extResp, "NewExternalIPAddress")
	extIP := net.ParseIP(extIPStr).To4()
	if extIP == nil || extIP.IsUnspecified() {
		return "", 0, nil, errors.New("upnp returned invalid external IP")
	}

	extPort := internalPort
	addBody := fmt.Sprintf(
		"<NewRemoteHost></NewRemoteHost>"+
			"<NewExternalPort>%d</NewExternalPort>"+
			"<NewProtocol>TCP</NewProtocol>"+
			"<NewInternalPort>%d</NewInternalPort>"+
			"<NewInternalClient>%s</NewInternalClient>"+
			"<NewEnabled>1</NewEnabled>"+
			"<NewPortMappingDescription>OIH-DirectP2P</NewPortMappingDescription>"+
			"<NewLeaseDuration>%d</NewLeaseDuration>",
		extPort, internalPort, localIP, lifetimeSec,
	)
	if _, err := upnpSOAPCall(controlURL, serviceType, "AddPortMapping", addBody); err != nil {
		return "", 0, nil, err
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			delBody := "<NewRemoteHost></NewRemoteHost>" +
				"<NewExternalPort>" + strconv.Itoa(extPort) + "</NewExternalPort>" +
				"<NewProtocol>TCP</NewProtocol>"
			_, _ = upnpSOAPCall(controlURL, serviceType, "DeletePortMapping", delBody)
		})
	}
	return extIP.String(), extPort, cleanup, nil
}
