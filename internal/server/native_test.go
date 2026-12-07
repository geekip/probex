package server

import (
	"context"
	"io"
	"maps"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"probex/internal/protocol"
)

func TestNativeHandshakeAdmission(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "native.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	adminKey := protocol.RandomID()
	s, err := New(store, Config{Password: adminKey, LocalNode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	nodeHello := func(name string, approved bool) protocol.NativeHello {
		t.Helper()
		key := protocol.RandomID()
		info := protocol.Info{Hostname: name}
		node, err := store.registerNode(name, hash(key), info, true, approved)
		if err != nil {
			t.Fatal(err)
		}
		return protocol.NativeHello{Purpose: "agent", NodeID: node.ID, Key: key, Name: name, Info: &info}
	}
	agent := nodeHello("approved", true)
	agent.Info.AgentVersion, agent.Info.UpdateTarget = "0.3.0", "linux-arm64"
	disabled := nodeHello("frozen", true)
	disabled.Info.AgentVersion, disabled.Info.UpdateTarget, disabled.Info.UpdateDisabled = "0.3.0", "linux-arm64", true
	other := nodeHello("second", true)
	pending := nodeHello("pending", false)
	admin := protocol.NativeHello{Purpose: "admin", Key: adminKey}
	wrongRole, wrongNode, wrongKey, externalLocal, previousVersion := agent, agent, agent, agent, admin
	wrongRole.Key = adminKey
	wrongNode.Key = other.Key
	wrongKey.Key = protocol.RandomID()
	externalLocal.NodeID = protocol.LocalNodeID
	previousVersion.Version = protocol.NativeWireVersion - 1

	for _, tt := range []struct {
		name             string
		hello            protocol.NativeHello
		wantType, wantID string
	}{
		{"administrator", admin, "welcome", ""},
		{"approved node", agent, "welcome", agent.NodeID},
		{"approved node with checks disabled", disabled, "welcome", disabled.NodeID},
		{"file connection", protocol.NativeHello{Purpose: "admin.file", Key: adminKey, NodeID: agent.NodeID}, "welcome", agent.NodeID},
		{"node credential for file management", protocol.NativeHello{Purpose: "admin.file", Key: agent.Key, NodeID: agent.NodeID}, "error", ""},
		{"node credential for administrator", protocol.NativeHello{Purpose: "admin", Key: agent.Key}, "error", ""},
		{"administrator credential for node", wrongRole, "error", ""},
		{"another node credential", wrongNode, "error", ""},
		{"incorrect node credential", wrongKey, "error", ""},
		{"pending node cannot open control", pending, "error", ""},
		{"built-in identity from external connection", externalLocal, "error", ""},
		{"previous wire version", previousVersion, "error", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			client, server := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				source := agentWebSocket
				if strings.HasPrefix(tt.hello.Purpose, "admin") {
					source = nativeSocket
				}
				s.handleConnection(ctx, server, source)
			}()
			defer func() {
				cancel()
				client.Close()
				<-done
			}()
			if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var err error
			if tt.hello.Version == 0 {
				err = protocol.WriteNativeHello(client, tt.hello)
			} else if _, err = io.WriteString(client, protocol.NativePreface); err == nil {
				err = protocol.WriteFrameJSON(client, tt.hello)
			}
			if err != nil {
				t.Fatal(err)
			}
			var reply protocol.Message
			if err := protocol.ReadFrameJSON(client, &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Type != tt.wantType || reply.Version != protocol.NativeWireVersion || (reply.Type == "welcome" && reply.ID != tt.wantID) {
				t.Fatalf("unexpected handshake reply %+v", reply)
			}
			if tt.hello.Purpose == "agent" && tt.wantType == "welcome" {
				if !reply.MetricsOnly {
					t.Fatal("missing dynamic report capability")
				}
				n, err := s.nodeWithStatus(tt.wantID)
				info := tt.hello.Info
				if err != nil || !n.Online || n.Info.AgentVersion != info.AgentVersion || n.Info.UpdateTarget != info.UpdateTarget || n.Info.UpdateDisabled != info.UpdateDisabled {
					t.Fatalf("handshake metadata: %+v, %v", n, err)
				}
			}
			if tt.wantType == "error" && reply.Error == "" {
				t.Fatal("rejected handshake omitted the reason")
			}
		})
	}
}

func TestMetricsReportsPreserveInventoryAndReplaceReadings(t *testing.T) {
	s, base, id, token := tunnelFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	readNode := func() protocol.Node {
		t.Helper()
		n, err := s.nodeWithStatus(id)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	syncReport := func(c *protocol.NativeSession) {
		t.Helper()
		if err := c.WriteJSON(ctx, protocol.Message{Type: "ping"}); err != nil {
			t.Fatal(err)
		}
		readReleaseMessage(t, ctx, c, "pong")
	}
	used := uint64(600)
	inventory := protocol.Info{
		Hostname: "host-a", OS: "linux", Arch: "arm64", CPUs: 4, AgentVersion: "0.3.0",
		Capabilities: &protocol.AgentCapabilities{FileManager: true},
		Metrics:      protocol.Metrics{DiskFree: &used, Errors: map[string]string{"cpu": "missing model", "network": "unavailable"}},
	}
	c := releaseControl(t, ctx, base, token, inventory)
	syncReport(c)
	original := readNode()
	if _, err := s.renameNode(id, "renamed"); err != nil {
		t.Fatal(err)
	}
	owner := &fileOwner{notices: make(chan fileEvent, 4), cancel: cancel}
	scope := updateScope{Topic: "nodes"}
	s.subscribeUpdate(owner, scope)
	defer s.unsubscribeUpdate(owner, scope)
	<-owner.notices // subscription acknowledgement
	report := func(m protocol.Metrics) protocol.Node {
		t.Helper()
		if err := c.WriteJSON(ctx, protocol.Message{Type: "metrics", Metrics: &m}); err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-owner.notices:
			if e.Type != "change" || e.Topic != "nodes" || e.ID != id {
				t.Fatal("unexpected metric notification", e)
			}
		case <-ctx.Done():
			t.Fatal("no node update for metrics report")
		}
		return readNode()
	}
	collected := time.Now().UTC()
	failed := report(protocol.Metrics{Uptime: 42, BytesRecv: &used, CollectedAt: collected, Errors: map[string]string{"disk": "detached"}})
	if failed.Name != "renamed" || failed.Info.Hostname != "host-a" || failed.Info.CPUs != 4 || failed.Info.AgentVersion != "0.3.0" ||
		failed.Info.Capabilities.Allows("tcp") || !failed.Info.Capabilities.Allows("file") ||
		failed.Info.DiskFree != nil || failed.Info.BytesRecv == nil || *failed.Info.BytesRecv != used ||
		failed.Info.Uptime != 42 || !failed.Info.CollectedAt.Equal(collected) || !failed.LastSeen.After(original.LastSeen) ||
		!maps.Equal(failed.Info.Errors, map[string]string{"cpu": "missing model", "disk": "detached"}) {
		t.Fatalf("failed sample or inventory lost: %+v", failed)
	}
	restored := report(protocol.Metrics{DiskFree: &used, Uptime: 45, CollectedAt: collected.Add(time.Second)})
	if restored.Info.DiskFree == nil || *restored.Info.DiskFree != used || restored.Info.BytesRecv != nil ||
		!maps.Equal(restored.Info.Errors, map[string]string{"cpu": "missing model"}) {
		t.Fatalf("old readings/errors survived a new sample: %+v", restored.Info)
	}
	c.Close()
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[id] == nil })
	offline := readNode()
	if offline.Online || offline.Info.Hostname != "host-a" || offline.Info.Uptime != 45 || !offline.LastSeen.Equal(restored.LastSeen) {
		t.Fatalf("offline snapshot: %+v", offline)
	}
	inventory.Hostname, inventory.CPUs, inventory.Errors = "host-b", 16, nil
	c = releaseControl(t, ctx, base, token, inventory)
	syncReport(c)
	updated := readNode()
	if updated.Info.Hostname != "host-b" || updated.Info.CPUs != 16 || len(updated.Info.Errors) != 0 {
		t.Fatalf("reconnect retained previous inventory: %+v", updated.Info)
	}
}

func TestSimultaneousControlWithSameToken(t *testing.T) {
	s, base, _, _ := tunnelFixture(t)
	issued, err := s.inviteNode("", "concurrent-first-use")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var replies [2]protocol.Message
	start := make(chan struct{})
	var clients sync.WaitGroup
	for i := range replies {
		clients.Go(func() {
			<-start
			c, err := dialTestAgent(ctx, base, protocol.NativeHello{Purpose: "agent", Token: issued.Token, Info: &protocol.Info{}})
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(func() { c.Close() })
			if err := protocol.NewNativeSession(c).ReadJSON(ctx, &replies[i]); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	clients.Wait()
	var winners, denied int
	for _, reply := range replies {
		switch {
		case reply.Type == "welcome" && reply.ID == issued.Node.ID:
			winners++
		case reply.Type == "error" && reply.Code == "denied":
			denied++
		}
	}
	if winners != 1 || denied != 1 {
		t.Fatalf("expected exactly one welcome and one rejection, got %+v", replies)
	}
}
