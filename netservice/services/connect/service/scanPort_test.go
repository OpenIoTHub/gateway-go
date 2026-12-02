package service

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/OpenIoTHub/utils/v2/models"
	"github.com/OpenIoTHub/utils/v2/msg"
)

func TestScanPortReturnsOpenPortAndExits(t *testing.T) {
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
	openPort := ln.Addr().(*net.TCPAddr).Port

	left, right := net.Pipe()
	cfg, _ := json.Marshal(models.ScanPort{
		Host:      "127.0.0.1",
		StartPort: openPort,
		EndPort:   openPort + 1,
	})
	done := make(chan error, 1)
	go func() {
		done <- ScanPort(left, &models.NewService{Type: "scanPort", Config: string(cfg)})
	}()

	right.SetReadDeadline(time.Now().Add(5 * time.Second))
	raw, err := msg.ReadMsg(right)
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := raw.(*models.JsonResponse)
	if !ok {
		t.Fatalf("unexpected %T", raw)
	}
	if resp.Code != 0 {
		t.Fatalf("code %d msg %s", resp.Code, resp.Msg)
	}
	var ports []int
	if err := json.Unmarshal([]byte(resp.Result), &ports); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range ports {
		if p == openPort {
			found = true
		}
		if p == openPort+1 {
			t.Fatalf("closed port %d reported open", p)
		}
	}
	if !found {
		t.Fatalf("open port %d missing from %v", openPort, ports)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ScanPort did not return")
	}
}
