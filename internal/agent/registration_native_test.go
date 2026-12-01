package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"probex/internal/protocol"
)

func TestPendingIdentityReconnectsAndReceivesDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	state := filepath.Join(t.TempDir(), "identity.json")
	result := make(chan error, 1)
	go func() {
		result <- Run(ctx, Config{Server: "tcp://" + listener.Addr().String(), Name: "office", State: state})
	}()
	accept := func(purpose string) (net.Conn, protocol.NativeHello) {
		t.Helper()
		if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
		}
		hello, err := protocol.ReadNativeHello(conn)
		if err != nil || hello.Purpose != purpose || hello.Info == nil {
			t.Fatalf("expected %q hello, purpose %q, info missing %v, error %v", purpose, hello.Purpose, hello.Info == nil, err)
		}
		return conn, hello
	}
	send := func(conn net.Conn, msg protocol.Message) {
		t.Helper()
		if err := protocol.WriteFrameJSON(conn, msg); err != nil {
			t.Fatal(err)
		}
	}
	first, hello := accept("register")
	if hello.Name != "office" || hello.NodeID != "" || hello.Key == "" {
		t.Fatal("initial registration identity incorrect")
	}
	status := protocol.Message{Type: "registration", ID: "42", Admission: "review"}
	send(first, status)
	first.Close()

	second, resumed := accept("register")
	if resumed.NodeID != status.ID || resumed.Key != hello.Key {
		t.Fatal("pending identity lost on disconnect")
	}
	send(second, status)
	status.Admission = "approved"
	send(second, status)
	if _, err := second.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("expected pending session to finish after approval: %v", err)
	}
	control, approved := accept("agent")
	if approved.NodeID != status.ID || approved.Key != hello.Key || approved.EnrollmentToken != "" {
		t.Fatal("control identity differs from approved registration")
	}
	send(control, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: status.ID})
	send(control, protocol.Message{Type: "revoked"})
	select {
	case err := <-result:
		if _, ok := err.(*permanentError); !ok {
			t.Fatalf("revocation did not stop agent: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	data, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var saved identity
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Enrolled || saved.ID != status.ID || saved.Key != hello.Key {
		t.Fatal("saved registration identity is incomplete")
	}
}
