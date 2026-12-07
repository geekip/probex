package agent

import (
	"context"
	"net"
	"testing"
	"time"

	"probex/internal/tunnel"
)

func TestUDPIdleTargetClosesFlow(t *testing.T) {
	target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a, b := net.Pipe()
	server := tunnel.New(ctx, b)
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxyUDP(ctx, tunnel.New(ctx, a), target.LocalAddr().String(), 30*time.Millisecond)
	}()
	defer func() { server.Close(); <-done }()
	if err := server.WriteDatagram(tunnel.Datagram{Flow: 1, Data: []byte("one")}); err != nil {
		t.Fatal(err)
	}
	end, err := server.ReadDatagram()
	if err != nil || !end.Close || end.Flow != 1 {
		t.Fatalf("idle flow end = %+v, err = %v", end, err)
	}
}
