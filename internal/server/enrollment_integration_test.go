package server_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probex/internal/agent"
	"probex/internal/protocol"
)

func TestAdminIssuedTokenAndSavedIdentity(t *testing.T) {
	f := newFixture(t, false)
	var issued struct {
		Node  protocol.Node
		Token string
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "joined-node"}, 200, &issued)
	raw, err := hex.DecodeString(issued.Token)
	if err != nil || len(raw) != 32 {
		t.Fatal("expected a 64-digit hex node token")
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "joined-node"}, 409, nil)
	oldToken := issued.Token
	f.rpc("nodes.enroll", issued.Node.ID, "", nil, 200, &issued)
	if raw, err := hex.DecodeString(issued.Token); err != nil || len(raw) != 32 || oldToken == issued.Token {
		t.Fatal("reissue did not generate a new node token")
	}

	tlsConfig, _ := testTLS(t)
	tlsServer := startEndpoint(t, f.app, "127.0.0.1:0", tlsConfig)
	defer tlsServer.Close()
	strict := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(strict, []byte(fmt.Sprintf(`{"server":%q,"token":%q,"verify_tls":true}`, tlsServer.AgentURL, issued.Token)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	err = agent.Run(ctx, agent.Config{ConfigPath: strict})
	cancel()
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("untrusted endpoint: %v", err)
	}

	original, err := json.Marshal(map[string]string{"server": f.http.AgentURL, "token": issued.Token})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.state, original, 0600); err != nil {
		t.Fatal(err)
	}
	f.join = issued.Token
	f.startAgent()
	node := f.node()
	if node.Admission != "approved" || node.ID != issued.Node.ID || node.Name != issued.Node.Name || node.JoinedAt == nil || node.KeyExpiresAt != nil {
		t.Fatal("wrong node or admission timestamps")
	}
	f.rpc("nodes.enroll", node.ID, "", nil, 409, nil)
	f.stopAgent()
	f.waitOffline(node.ID)
	f.startAgent()
	if again := f.node(); again.ID != node.ID || again.JoinedAt == nil || !again.JoinedAt.Equal(*node.JoinedAt) {
		t.Fatal("restart changed node identity or join time")
	}
	data, err := os.ReadFile(f.state)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatal("Agent rewrote the configured long-term token or the config file", err)
	}
}

func TestOnlyAgentControlActivatesAdminToken(t *testing.T) {
	f := newFixture(t, true)
	var issued struct {
		Node  protocol.Node
		Token string
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "pending"}, 200, &issued)
	info := &protocol.Info{}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, h := range []protocol.NativeHello{
		{Purpose: "register", RegistrationID: protocol.RandomID(), Token: issued.Token, Info: info},
		{Purpose: "agent.update", NodeID: issued.Node.ID, Token: issued.Token, Info: info},
		{Purpose: "data", NodeID: issued.Node.ID, Token: issued.Token, StreamPurpose: "tcp", StreamID: "absent", Ticket: "absent"},
	} {
		c, err := f.http.dialAgent(ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		var reply protocol.Message
		err = protocol.NewNativeSession(c).ReadJSON(ctx, &reply)
		c.Close()
		if err != nil || reply.Type != "error" {
			t.Fatalf("%s accepted a pending node token: %v", h.Purpose, err)
		}
		var n protocol.Node
		f.rpc("nodes.get", issued.Node.ID, "", nil, 200, &n)
		if n.Admission != "invited" || n.JoinedAt != nil || n.KeyExpiresAt == nil {
			t.Fatalf("%s changed the pending node", h.Purpose)
		}
	}
	f.join = issued.Token
	writeAgentConfig(t, f.state, f.http.AgentURL, f.join)
	f.startAgent()
	if n := f.node(); n.ID != issued.Node.ID {
		t.Fatal("control did not activate the original node")
	}
}
