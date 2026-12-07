package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"
)

func reportCapabilities(t *testing.T, conn *protocol.NativeSession, caps *protocol.AgentCapabilities) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := conn.WriteJSON(ctx, protocol.Message{Type: "info", Info: &protocol.Info{Capabilities: caps}}); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(ctx, protocol.Message{Type: "ping"}); err != nil {
		t.Fatal(err)
	}
	for {
		var m protocol.Message
		if err := conn.ReadJSON(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if m.Type == "pong" {
			return
		}
		if m.Type != "stream_close" {
			t.Fatalf("unexpected message when reporting capabilities: %s", m.Type)
		}
	}
}

func TestInternalAgentCapabilities(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, tc := range []struct {
		name string
		want protocol.AgentCapabilities
	}{
		{"terminal", protocol.AgentCapabilities{Terminal: true}},
		{"command", protocol.AgentCapabilities{Command: true}},
		{"forward", protocol.AgentCapabilities{Forward: true}},
		{"file_manager", protocol.AgentCapabilities{FileManager: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultDiskConfig()
			cfg.InternalAgent.EnableTerminal = tc.want.Terminal
			cfg.InternalAgent.EnableCommand = tc.want.Command
			cfg.InternalAgent.EnableForward = tc.want.Forward
			cfg.InternalAgent.EnableFileManager = tc.want.FileManager
			s, err := New(store, Config{Password: "admin", LocalNode: true, settings: &settingsStore{data: cfg}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			node, err := s.nodeWithStatus(protocol.LocalNodeID)
			if err != nil {
				t.Fatal(err)
			}
			if !node.Online || node.Info.Capabilities == nil || *node.Info.Capabilities != tc.want {
				t.Fatalf("built-in node online=%t capabilities=%+v, want %+v", node.Online, node.Info.Capabilities, tc.want)
			}
		})
	}
}

func TestAgentReportedCapabilitiesOnOperations(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	caps := protocol.AgentCapabilities{Command: true, Forward: true}
	reportCapabilities(t, control, &caps)
	node, err := s.nodeWithStatus(id)
	if err != nil || node.Info.Capabilities == nil || *node.Info.Capabilities != caps {
		t.Fatalf("node details: %+v, %v", node.Info.Capabilities, err)
	}
	nodes, err := s.nodesWithStatus()
	if err != nil || len(nodes) != 1 || nodes[0].Info.Capabilities == nil || *nodes[0].Info.Capabilities != caps {
		t.Fatalf("node list: %+v, %v", nodes, err)
	}
	// The terminal and file switches do not suppress one-off commands.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := s.startCommand(id, commandInput{Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	var m protocol.Message
	if err = control.ReadJSON(ctx, &m); err != nil || m.Type != "exec" || m.ID != c.ID {
		t.Fatal(m, err)
	}
	status := 0
	if err = control.WriteJSON(ctx, protocol.Message{Type: "result", ID: c.ID, ExitCode: &status}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.reserveTerminal(id, cancel); err == nil || classifyError(err).Code != "terminal_disabled" {
		t.Fatal(err)
	}
	reply, body, err := s.callFile(ctx, id, nil, files.Request{Op: "list"}, nil)
	if err != nil || reply.Failure == nil || reply.Failure.HTTPStatus() != 403 {
		t.Fatal(reply, err)
	}
	body.Close()

	caps = protocol.AgentCapabilities{Terminal: true, FileManager: true}
	reportCapabilities(t, control, &caps)
	if _, err = s.startCommand(id, commandInput{Command: "true"}); err == nil || classifyError(err).Code != "command_disabled" {
		t.Fatal(err)
	}
	p, terminal, err := s.reserveTerminal(id, cancel)
	if err != nil {
		t.Fatal(err)
	}
	s.releaseTerminal(p, terminal)
	saved, err := s.store.command(c.ID)
	if err != nil || saved.Status != "succeeded" {
		t.Fatal(saved, err)
	}
}

func TestSavedForwardTracksAgentCapability(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	reserve, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserve.Addr().String()
	reserve.Close()
	f, err := s.saveForward("", Forward{NodeID: id, Protocol: "tcp+udp", ListenAddr: addr, TargetHost: "127.0.0.1", TargetPort: 1})
	if err != nil || f.Status != "ready" {
		t.Fatal(f, err)
	}
	client, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var open protocol.Message
	if err = control.ReadJSON(ctx, &open); err != nil || open.Purpose != "tcp" {
		t.Fatal(open, err)
	}
	data := dataPeer(t, base, protocol.NativeHello{Purpose: "data", Token: key, NodeID: id, StreamID: open.ID, StreamPurpose: "tcp", Ticket: open.Ticket}, "welcome")

	reportCapabilities(t, control, &protocol.AgentCapabilities{})
	requireClosedData(t, client)
	requireClosedData(t, data)
	stored, err := s.forwardWithStatus(id, f.ID)
	if err != nil || stored.Status != "disabled" || stored.Error == "" {
		t.Fatal(stored, err)
	}
	for _, ruleID := range []string{"", f.ID} {
		if _, err = s.saveForward(ruleID, f); err == nil || classifyError(err).Code != "forward_disabled" {
			t.Fatal(ruleID, err)
		}
	}
	// Simulate a second server's startup from the saved database. A disabled
	// rule remains removable and neither TCP nor UDP reserves the port.
	other, err := New(s.store, Config{Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	rules, err := other.listForwards(id)
	if err != nil || len(rules) != 1 || rules[0].Status != "disabled" {
		other.Close()
		t.Fatal(rules, err)
	}
	free, err := listenForward(f, forwardSockets{})
	other.Close()
	if err != nil {
		t.Fatal(err)
	}
	free.closeExcept(forwardSockets{})

	// A legacy Agent reconnects without a capability report.
	control.Close()
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[id] == nil })
	control = controlPeer(t, base, id, key)
	reportCapabilities(t, control, nil)
	stored, err = s.forwardWithStatus(id, f.ID)
	if err != nil || stored.Status != "ready" {
		t.Fatal(stored, err)
	}
	if _, err = listenForward(f, forwardSockets{}); err == nil {
		t.Fatal("resumed rule did not bind")
	}
	reportCapabilities(t, control, &protocol.AgentCapabilities{})
	if err = s.removeForward(f.ID); err != nil {
		t.Fatal(err)
	}
	rules, err = s.listForwards(id)
	if err != nil || len(rules) != 0 {
		t.Fatal(rules, err)
	}
}
