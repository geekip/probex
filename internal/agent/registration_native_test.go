package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probex/internal/protocol"
)

func TestPendingIdentityReconnectsAndReceivesDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	incoming := make(chan net.Conn)
	server := httptest.NewServer(agentTestHandler(t, func(conn net.Conn) {
		select {
		case incoming <- conn:
			<-ctx.Done()
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	state := filepath.Join(t.TempDir(), "identity.json")
	result := make(chan error, 1)
	go func() {
		result <- Run(ctx, Config{Server: "ws://" + server.Listener.Addr().String(), ConfigPath: state, UpdateDisabled: true, ForwardDisabled: true, CommandDisabled: true})
	}()
	accept := func(purpose string) (net.Conn, protocol.NativeHello) {
		t.Helper()
		var conn net.Conn
		select {
		case conn = <-incoming:
		case <-ctx.Done():
			t.Fatalf("waiting for %s hello: %v", purpose, ctx.Err())
		}
		t.Cleanup(func() { conn.Close() })
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
		}
		hello, err := protocol.ReadNativeHello(conn)
		if err != nil || hello.Purpose != purpose {
			t.Fatalf("expected %q hello, got %q, error %v", purpose, hello.Purpose, err)
		}
		if purpose == "data" {
			return conn, hello
		}
		if hello.Info == nil {
			t.Fatalf("%s omitted telemetry", purpose)
		}
		if hello.Name != "" || hello.NodeID != "" {
			t.Fatalf("Agent sent a node name or ID during %s", purpose)
		}
		if hello.Info.AgentVersion != protocol.Version || hello.Info.UpdateTarget != updateTarget() || !hello.Info.UpdateDisabled || hello.Info.InstallUpdates {
			t.Fatalf("%s reported incorrect update metadata: %+v", purpose, hello.Info)
		}
		capabilities := protocol.AgentCapabilities{Terminal: true, FileManager: true}
		if hello.Info.Capabilities == nil || *hello.Info.Capabilities != capabilities {
			t.Fatalf("%s reported incorrect capabilities: %+v", purpose, hello.Info.Capabilities)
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
	if hello.RegistrationID == "" || hello.Token != "" {
		t.Fatal("initial registration identity incorrect")
	}
	status := protocol.Message{Type: "registration", Admission: "review"}
	send(first, status)
	first.Close()

	second, resumed := accept("register")
	if resumed.RegistrationID != hello.RegistrationID || resumed.Token != "" {
		t.Fatal("pending identity lost on disconnect")
	}
	send(second, status)
	status.Admission = "approved"
	status.Token = protocol.RandomID()
	send(second, status)
	if _, err := second.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("expected pending session to finish after approval: %v", err)
	}
	control, approved := accept("agent")
	if approved.Token != status.Token || approved.RegistrationID != "" {
		t.Fatal("control identity differs from approved registration")
	}
	send(control, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: "42", ReportInterval: 5})
	var report struct {
		Type string
		Info map[string]json.RawMessage
	}
	if err := protocol.ReadFrameJSON(control, &report); err != nil || report.Type != "info" {
		t.Fatalf("expected periodic info, got %q: %v", report.Type, err)
	}
	for _, field := range []string{"agent_version", "update_target", "update_disabled", "install_updates"} {
		if _, present := report.Info[field]; present {
			t.Fatalf("periodic info repeated handshake field %s", field)
		}
	}
	if report.Info["capabilities"] == nil || report.Info["cpu_percent"] == nil || report.Info["collected_at"] == nil {
		t.Fatal("periodic info omitted capabilities or telemetry")
	}
	send(control, protocol.Message{Type: "stream_open", ID: "file1", Purpose: "file", Ticket: "ticket"})
	stream, dataHello := accept("data")
	if dataHello.NodeID != "42" || dataHello.Token != status.Token || dataHello.Name != "" {
		t.Fatal("data handshake did not use the server-issued identity")
	}
	stream.Close()
	send(control, protocol.Message{Type: "revoked"})
	if _, err := io.Copy(io.Discard, control); err != nil {
		t.Fatalf("control connection did not close cleanly: %v", err)
	}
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
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"name", "id", "node_id", "registration_id"} {
		if _, present := fields[field]; present {
			t.Fatalf("enrolled Agent persisted %s", field)
		}
	}
	var cfg diskConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Token != status.Token || cfg.RegistrationID != "" {
		t.Fatal("saved registration identity is incomplete")
	}
}

// The peer receiving an authenticated control connection cannot override the
// owner's disabled features when requesting commands or data connections.
func TestDisabledCapabilitiesRejectControlRequests(t *testing.T) {
	token := protocol.RandomID()
	config := putAgentConfig(t, `{"server":"ws://127.0.0.1:9000","token":"`+token+`","enable_terminal":false,"enable_command":false,"enable_file_manager":false,"enable_forward":false}`)
	cfg, err := (Config{ConfigPath: config}).prepare()
	if err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := connect(ctx, cfg, cfg.collectHostInfo(ctx), "", func(_ context.Context, h protocol.NativeHello) (net.Conn, error) {
			if h.Purpose != "agent" || h.Token != token {
				return nil, errors.New("unexpected data connection")
			}
			return client, nil
		})
		done <- e
	}()
	peer := protocol.NewNativeSession(server)
	if err := peer.WriteJSON(ctx, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: "7"}); err != nil {
		t.Fatal(err)
	}
	for _, request := range []protocol.Message{
		{Type: "stream_open", ID: "1", Ticket: "test", Purpose: "terminal"},
		{Type: "stream_open", ID: "2", Ticket: "test", Purpose: "file"},
		{Type: "stream_open", ID: "4", Ticket: "test", Purpose: "tcp"},
		{Type: "stream_open", ID: "5", Ticket: "test", Purpose: "udp"},
		{Type: "exec", ID: "3", Command: "echo", TimeoutSeconds: 1},
	} {
		if err := peer.WriteJSON(ctx, request); err != nil {
			t.Fatal(err)
		}
		var reply protocol.Message
		if err := peer.ReadJSON(ctx, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID != request.ID || !strings.Contains(reply.Error, "disabled") {
			t.Fatal(reply.Type, reply.Error)
		}
		if request.Type == "exec" && reply.Type != "result" || request.Type == "stream_open" && reply.Type != "stream_error" {
			t.Fatal(reply.Type)
		}
	}
	server.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestDisabledTerminalStillAllowsCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		cfg := Config{TerminalDisabled: true}
		_, err := connect(ctx, cfg, cfg.collectHostInfo(ctx), protocol.LocalNodeID, func(_ context.Context, hello protocol.NativeHello) (net.Conn, error) {
			want := protocol.AgentCapabilities{Command: true, Forward: true, FileManager: true}
			if hello.Info == nil || hello.Info.Capabilities == nil || *hello.Info.Capabilities != want {
				return nil, errors.New("incorrect built-in Agent capabilities")
			}
			return client, nil
		})
		done <- err
	}()
	peer := protocol.NewNativeSession(server)
	if err := peer.WriteJSON(ctx, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: protocol.LocalNodeID}); err != nil {
		t.Fatal(err)
	}
	if err := peer.WriteJSON(ctx, protocol.Message{Type: "exec", ID: "1", Command: "echo independent", TimeoutSeconds: 2}); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for {
		var m protocol.Message
		if err := peer.ReadJSON(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if m.Type == "output" {
			text.Write(m.Data)
		}
		if m.Type == "result" {
			if m.ExitCode == nil || *m.ExitCode != 0 || m.Error != "" || strings.TrimSpace(text.String()) != "independent" {
				t.Fatalf("command did not finish successfully: %+v, %q", m, text.String())
			}
			break
		}
	}
	server.Close()
	<-done
}
