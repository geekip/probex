package protocol

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestAgentEndpoint(t *testing.T) {
	for raw, path := range map[string]string{
		"tcp://localhost:17892": "", "tls://[::1]:17892": "",
		"ws://localhost": AgentWebSocketPath, "wss://example.test/": AgentWebSocketPath,
		"ws://[::1]:17892": AgentWebSocketPath, "wss://example.test/probex/agent": "/probex/agent",
	} {
		u, err := ParseAgentEndpoint(raw)
		if err != nil || u.Path != path {
			t.Fatalf("parse %s: %v, %v", raw, u, err)
		}
	}
	for _, raw := range []string{
		"tcp://localhost", "tls://localhost:123/path", "https://example.test", "ws:///ws/agent",
		"ws://example.test:0", "ws://example.test:65536", "ws://example.test:", "ws://::1:123",
		"wss://user@example.test", "wss://example.test/?token=x", "wss://example.test/#anchor",
	} {
		if _, err := ParseAgentEndpoint(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestAgentWebSocketLivesPastSetup(t *testing.T) {
	resume := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxy/probex" {
			t.Errorf("unexpected proxy path %s", r.URL.Path)
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
		hello, err := ReadNativeHello(conn)
		if err != nil || hello.Purpose != "agent" || hello.Token != "test-token" {
			t.Errorf("wrong opening frame: %v, %v", hello, err)
			return
		}
		<-resume
		if err := WriteFrameJSON(conn, Message{Type: "welcome"}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	dial, err := NewAgentDialer("ws"+strings.TrimPrefix(server.URL, "http")+"/proxy/probex", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	setup, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	conn, err := dial(setup, NativeHello{Purpose: "agent", Token: "test-token"})
	cancel()
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var reply Message
	if err := ReadFrameJSON(conn, &reply); err != nil || reply.Type != "welcome" {
		t.Fatalf("connection failed after setup ended: %v, %v", reply, err)
	}
}

func TestAgentWebSocketRejectsRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("Agent followed redirect to another endpoint")
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	dial, err := NewAgentDialer("ws"+strings.TrimPrefix(redirect.URL, "http"), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dial(t.Context(), NativeHello{Purpose: "agent", Token: "test-token"}); !errors.Is(err, ErrAgentUpgrade) {
		t.Fatalf("redirect must fail the upgrade: %v", err)
	}
}
