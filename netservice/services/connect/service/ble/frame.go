package ble

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// maxFrame 是一帧 JSON 的最大字节数（§6.6）：N 为 0 或大于它是协议错误。
const maxFrame = 65536

// errFrameSize：长度前缀为 0 或超过 maxFrame。这是协议错误，流要关掉。
var errFrameSize = errors.New("ble frame length is 0 or larger than 65536")

// errTooLarge：要发出的内容编成 JSON 之后超过了一帧的上限。
var errTooLarge = errors.New("message does not fit in a 64 KiB frame")

// readFrame 读一帧：[uint32 大端 N][N 字节 JSON]。
func readFrame(r io.Reader) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > maxFrame {
		return nil, errFrameSize
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return body, nil
}

// encodeFrame 把 v 编成 JSON 再加上长度前缀。
func encodeFrame(v interface{}) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(body) > maxFrame {
		return nil, errTooLarge
	}
	frame := make([]byte, 4, 4+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	return append(frame, body...), nil
}
