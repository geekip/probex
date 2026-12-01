package agent

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"probex/internal/protocol"
	"probex/internal/tunnel"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentEntryNeverFollowsRedirects(t *testing.T) {
	var reached atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		w.WriteHeader(200)
	}))
	defer destination.Close()
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer entry.Close()
	ctx := t.Context()
	ws := strings.Replace(entry.URL, "http", "ws", 1) + "/agent"
	checks := map[string]func() error{
		"registration": func() error {
			return Run(ctx, Config{Server: entry.URL, Name: "sample", State: filepath.Join(t.TempDir(), "id")})
		},
		"control": func() error { return Run(ctx, Config{Server: ws, State: filepath.Join(t.TempDir(), "id")}) },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); err == nil || reached.Load() {
				t.Fatalf("unexpected redirect result: %v, reached destination: %v", err, reached.Load())
			}
		})
	}
}

func TestTerminalResizeBurstKeepsLatest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	term := &terminalSession{ctx: ctx, cancel: cancel, resize: make(chan protocol.Message, 1)}
	session := &session{terminals: map[string]*terminalSession{"term": term}}
	for col := 1; col <= 1000; col++ {
		if err := session.terminalControl(protocol.Message{Type: "term_resize", ID: "term", Cols: col, Rows: 24}); err != nil {
			t.Fatal(err)
		}
	}
	if ctx.Err() != nil {
		t.Fatal("resize burst canceled an active terminal")
	}
	select {
	case latest := <-term.resize:
		if latest.Cols != 1000 {
			t.Fatal(latest)
		}
	default:
		t.Fatal("missing last size")
	}
}

func TestUDPWriteFailureClosesOnlyItsFlow(t *testing.T) {
	target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		buf := make([]byte, 128)
		for {
			n, addr, err := target.ReadFromUDP(buf)
			if err != nil {
				return
			}
			target.WriteToUDP(buf[:n], addr)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan struct{})
	agent, client := net.Pipe()
	go func() {
		defer close(done)
		_ = proxyUDP(ctx, tunnel.New(ctx, agent), target.LocalAddr().String(), 10*time.Second)
	}()
	stream := tunnel.New(ctx, client)
	defer func() { stream.Close(); <-done }()
	exchange := func(send, want tunnel.Datagram) {
		t.Helper()
		if err := stream.WriteDatagram(send); err != nil {
			t.Fatal(err)
		}
		got, err := stream.ReadDatagram()
		if err != nil || got.Flow != want.Flow || got.Close != want.Close || string(got.Data) != string(want.Data) {
			t.Fatalf("unexpected datagram for flow %d: %+v, %v", send.Flow, got, err)
		}
	}
	good := tunnel.Datagram{Flow: 1, Data: []byte("active visitor")}
	exchange(good, good)
	// The tunnel can carry this payload size, but a UDP socket cannot write it.
	exchange(tunnel.Datagram{Flow: 2, Data: make([]byte, tunnel.MaxDatagram)}, tunnel.Datagram{Flow: 2, Close: true})
	exchange(good, good)
}
