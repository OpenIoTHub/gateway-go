// Package datagram 实现 NewService{Type:"datagram"}（PROTOCOL.md §6.4）：
// 在网关上开 UDP 套接字，经一条流按报文收发。它与具体的设备协议无关，
// Matter、CoAP 这类"一个套接字和多台设备互发完整报文"的协议都经它到达局域网。
package datagram

import (
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
)

const (
	familyIPv4 = 4
	familyIPv6 = 6

	// 帧体里负载之前的部分：地址族 1 字节 + 地址 + 端口 2 字节。
	headerIPv4 = 1 + 4 + 2
	headerIPv6 = 1 + 16 + 2

	// maxBody 是帧体的上限：长度前缀是 uint16。
	maxBody = 0xffff
	// MaxPayload 是一帧里能装下的负载上限（按较长的 IPv6 帧头算）。
	MaxPayload = maxBody - headerIPv6
)

// errShortFrame：帧体比它的地址族的帧头还短（或者根本没有帧体）。这是协议错误，流要关掉。
var errShortFrame = errors.New("datagram frame is shorter than its header")

// encodeFrame 把"来自 / 发往 addr 的报文 payload"编成一帧。
// addr 必须是 IPv4 或 IPv6（不带区域），payload 不超过 MaxPayload。
func encodeFrame(addr netip.AddrPort, payload []byte) []byte {
	ip := addr.Addr()
	var frame []byte
	if ip.Is4() {
		frame = make([]byte, 2, 2+headerIPv4+len(payload))
		frame = append(frame, familyIPv4)
		a := ip.As4()
		frame = append(frame, a[:]...)
	} else {
		frame = make([]byte, 2, 2+headerIPv6+len(payload))
		frame = append(frame, familyIPv6)
		a := ip.As16()
		frame = append(frame, a[:]...)
	}
	frame = binary.BigEndian.AppendUint16(frame, addr.Port())
	frame = append(frame, payload...)
	binary.BigEndian.PutUint16(frame, uint16(len(frame)-2))
	return frame
}

// readFrame 从流里读一帧。known 为 false 表示地址族不认识：这一帧已经整个读掉，调用方跳过它。
// 帧体比帧头短时返回 errShortFrame。返回的 payload 借用 buf，下一次调用之前有效。
func readFrame(r io.Reader, buf []byte) (addr netip.AddrPort, payload []byte, known bool, err error) {
	var prefix [2]byte
	if _, err = io.ReadFull(r, prefix[:]); err != nil {
		return
	}
	n := int(binary.BigEndian.Uint16(prefix[:]))
	if n == 0 {
		err = errShortFrame
		return
	}
	body := buf[:n]
	if _, err = io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return
	}
	switch body[0] {
	case familyIPv4:
		if n < headerIPv4 {
			err = errShortFrame
			return
		}
		ip := netip.AddrFrom4([4]byte(body[1:5]))
		addr = netip.AddrPortFrom(ip, binary.BigEndian.Uint16(body[5:7]))
		return addr, body[headerIPv4:], true, nil
	case familyIPv6:
		if n < headerIPv6 {
			err = errShortFrame
			return
		}
		ip := netip.AddrFrom16([16]byte(body[1:17]))
		addr = netip.AddrPortFrom(ip, binary.BigEndian.Uint16(body[17:19]))
		return addr, body[headerIPv6:], true, nil
	}
	return netip.AddrPort{}, nil, false, nil
}
