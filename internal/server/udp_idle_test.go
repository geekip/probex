package server

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"probex/internal/tunnel"
)

func TestUDPIdleReleasesOnlyAfterLastVisitor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		stream := tunnel.New(context.Background(), a)
		remote := tunnel.New(context.Background(), b)
		defer stream.Close()
		defer remote.Close()
		one := netip.MustParseAddrPort("127.0.0.1:30001")
		two := netip.MustParseAddrPort("127.0.0.1:30002")
		now := time.Now()
		u := &udpForward{
			stream: stream, idle: time.Minute,
			sources: map[netip.AddrPort]uint64{one: 1, two: 2},
			flows:   map[uint64]udpVisitor{1: {one, now}, 2: {two, now}},
		}
		go new(Server).expireUDP(&forwardRuntime{}, u, stream)
		time.Sleep(50 * time.Second)
		u.mu.Lock()
		u.flows[2] = udpVisitor{two, time.Now()}
		u.mu.Unlock()
		d, err := remote.ReadDatagram()
		if err != nil || !d.Close || d.Flow != 1 {
			t.Fatalf("expired visitor = %+v, err = %v", d, err)
		}
		time.Sleep(49 * time.Second)
		select {
		case <-stream.Done():
			t.Fatal("closed the stream while a visitor was active")
		default:
		}
		<-stream.Done()
		if u.stream != nil || len(u.flows) != 0 || len(u.sources) != 0 {
			t.Fatal("idle stream retained visitor state")
		}
	})
}
