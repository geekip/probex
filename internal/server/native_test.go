package server

import (
	"context"
	"io"
	"net"
	"path/filepath"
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
				s.serveNative(ctx, server)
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
			if tt.wantType == "error" && reply.Error == "" {
				t.Fatal("rejected handshake omitted the reason")
			}
		})
	}
}
