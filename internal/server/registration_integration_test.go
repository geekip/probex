package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http/httptest"
	"os"
	"probex/internal/agent"
	"probex/internal/protocol"
	"probex/internal/server"
	"testing"
	"time"
)

func candidate(f *fixture, proof, name, want string) protocol.Message {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	conn, err := f.http.dialAgent(ctx, protocol.NativeHello{Purpose: "register", RegistrationID: proof, Name: name, Info: &protocol.Info{}})
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close()
	var reply protocol.Message
	if err := protocol.NewNativeSession(conn).ReadJSON(ctx, &reply); err != nil {
		f.t.Fatal(err)
	}
	if want == "error" {
		if reply.Type != "error" || reply.Error == "" {
			f.t.Fatalf("expected registration rejection, got %+v", reply)
		}
	} else if reply.Type != "registration" || reply.Admission != want || reply.ID == "" {
		f.t.Fatalf("expected registration %s, got %+v", want, reply)
	}
	return reply
}

func TestRegistrationApprovalGatesControlAndRejectionReleasesName(t *testing.T) {
	f := newFixture(t, true)
	key := protocol.RandomID()
	reply := candidate(f, key, "", "review")
	id := reply.ID
	var n protocol.Node
	f.rpc("nodes.get", id, "", nil, 200, &n)
	if n.Name != "node-"+id || n.Admission != "review" || n.Status != "review" || n.JoinMode != "request" || n.JoinedAt != nil {
		t.Fatal(n)
	}
	if got := candidate(f, key, "request-node", "review"); got.ID != id {
		t.Fatal("reconnected registration changed node ID", got.ID)
	}
	other := candidate(f, protocol.RandomID(), "request-node", "review")
	if other.ID == id {
		t.Fatal("independent requests shared a node")
	}
	var otherNode protocol.Node
	f.rpc("nodes.get", other.ID, "", nil, 200, &otherNode)
	if otherNode.Name != "node-"+other.ID {
		t.Fatal("client supplied the display name", otherNode)
	}
	f.rpc("commands.start", id, "", map[string]any{"command": "id", "timeout_seconds": 5}, 409, nil)
	f.rpc("nodes.reject", id, "", map[string]string{}, 200, &n)
	if n.Status != "rejected" {
		t.Fatal(n)
	}
	candidate(f, key, "request-node", "rejected")
	var invitation struct {
		Node  protocol.Node `json:"node"`
		Token string        `json:"token"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": n.Name}, 200, &invitation)
	f.rpc("nodes.approve", id, "", map[string]string{}, 409, nil)
	f.rpc("nodes.approve", invitation.Node.ID, "", map[string]string{}, 409, nil)
}

func TestServerGeneratedNamePreservesAdministratorChoice(t *testing.T) {
	f := newFixture(t, true)
	f.rpc("nodes.add", "", "", map[string]string{"name": "node-2"}, 200, nil)
	proof := protocol.RandomID()
	reply := candidate(f, proof, "", "review")
	var n protocol.Node
	f.rpc("nodes.get", reply.ID, "", nil, 200, &n)
	if n.ID != "2" || n.Name != "node-2-2" {
		t.Fatal("conflicting name was not disambiguated", n)
	}
	f.rpc("nodes.approve", n.ID, "", nil, 200, nil)
	f.rpc("nodes.rename", n.ID, "", map[string]string{"name": "renamed-by-admin"}, 200, nil)
	if candidate(f, proof, "client-supplied", "approved").ID != n.ID {
		t.Fatal("resumed registration changed ID")
	}
	f.rpc("nodes.get", n.ID, "", nil, 200, &n)
	if n.Name != "renamed-by-admin" {
		t.Fatal("client changed server name", n)
	}
}

func TestPendingRegistrationReceivesDecision(t *testing.T) {
	for _, decision := range []struct{ action, admission string }{{"approve", "approved"}, {"reject", "rejected"}, {"delete", "deleted"}} {
		t.Run(decision.action, func(t *testing.T) {
			f := newFixture(t, true)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			key := protocol.RandomID()
			const name = "request"
			conn, err := f.http.dialAgent(ctx, protocol.NativeHello{Purpose: "register", RegistrationID: key, Name: name, Info: &protocol.Info{}})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			session := protocol.NewNativeSession(conn)
			var pending protocol.Message
			if err := session.ReadJSON(ctx, &pending); err != nil || pending.Type != "registration" || pending.Admission != "review" || pending.ID == "" {
				t.Fatal("expected pending registration", pending, err)
			}
			if decision.action == "delete" {
				f.rpc("nodes.remove", pending.ID, "", nil, 200, nil)
			} else {
				f.rpc("nodes."+decision.action, pending.ID, "", nil, 200, nil)
			}
			var result protocol.Message
			if err := session.ReadJSON(ctx, &result); err != nil || result.Type != "registration" || result.Admission != decision.admission || result.ID != pending.ID {
				t.Fatalf("decision push: %+v, %v", result, err)
			}
			if (decision.admission == "approved") != (result.Token != "") || pending.Token != "" {
				t.Fatal("approval must gate issuance")
			}
			if decision.action != "delete" {
				again := candidate(f, key, name, decision.admission)
				if again.Token != result.Token {
					t.Fatal("registration lost before confirmation must reissue the same token")
				}
			}
		})
	}
}

func TestProactiveAgentWaitsThenJoinsAndRejoins(t *testing.T) {
	f := newFixture(t, true)
	cfg := writeAgentConfig(t, f.state, f.http.AgentURL, "")
	start := func() {
		ctx, cancel := context.WithCancel(context.Background())
		f.cancel = cancel
		f.done = make(chan error, 1)
		go func() {
			f.done <- agent.Run(ctx, cfg)
		}()
	}
	waiting := func() protocol.Node {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var nodes []protocol.Node
			f.rpc("nodes.list", "", "", nil, 200, &nodes)
			for _, n := range nodes {
				if n.Name == "node-"+n.ID && n.Admission == "review" {
					return n
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("request missing")
		return protocol.Node{}
	}
	start()
	review := waiting()
	if review.Online {
		t.Fatal("review node connected")
	}
	f.rpc("nodes.approve", review.ID, "", map[string]string{}, 200, nil)
	first := f.node()
	if first.ID != review.ID || first.JoinedAt == nil {
		t.Fatal(first)
	}
	result := f.wait(f.command(first.ID, "printf APPROVED", 5))
	if string(result.Stdout) != "APPROVED" {
		t.Fatal(result)
	}
	f.stopAgent()
	f.rpc("nodes.remove", first.ID, "", nil, 200, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	err := agent.Run(ctx, cfg)
	cancel()
	if err == nil {
		t.Fatal("deleted identity reconnected")
	}
	writeAgentConfig(t, f.state, f.http.AgentURL, "") // Request a fresh enrollment.
	start()
	second := waiting()
	if second.ID == first.ID {
		t.Fatal("rejoin reused revoked identity")
	}
	f.rpc("nodes.approve", second.ID, "", map[string]string{}, 200, nil)
	if got := f.node(); got.ID != second.ID {
		t.Fatal(got)
	}
}

func TestDeletedNameRecreatedAndNewKeyReplacesSavedIdentity(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	first := f.node()
	f.stopAgent()
	f.rpc("nodes.remove", first.ID, "", nil, 200, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	err := agent.Run(ctx, agent.Config{ConfigPath: f.state})
	cancel()
	if err == nil {
		t.Fatal("revoked token accepted")
	}
	var next struct {
		Node  protocol.Node `json:"node"`
		Token string        `json:"token"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "test-node"}, 200, &next)
	if next.Node.ID == first.ID {
		t.Fatal("deleted record reused")
	}
	f.join = next.Token
	writeAgentConfig(t, f.state, f.http.AgentURL, f.join)
	f.startAgent()
	if got := f.node(); got.ID != next.Node.ID {
		t.Fatal("new key did not replace saved identity", got)
	}
}

func TestTLSArgumentsAndTrustedProxyCookies(t *testing.T) {
	for _, args := range [][]string{{"listen", "--tls"}, {"listen", "--allow-http"}, {"listen", "--token", "old"}, {"listen", "--tls-cert", "missing.pem"}, {"list", "--token", "old"}} {
		if err := server.Main(args); err == nil {
			t.Fatal("old or incomplete flags accepted", args)
		}
	}
	f := newFixture(t, false)
	for _, c := range []struct {
		remote, forwarded string
		tls, secure       bool
	}{{"127.0.0.1:1", "", false, false}, {"127.0.0.1:1", "https", false, true}, {"198.51.100.1:1", "https", false, false}, {"198.51.100.1:1", "", true, true}} {
		body, _ := json.Marshal(map[string]string{"password": f.admin})
		req := httptest.NewRequest("POST", "http://probe.test/api/login", bytes.NewReader(body))
		req.RemoteAddr = c.remote
		req.Header.Set("X-Forwarded-Proto", c.forwarded)
		if c.tls {
			req.TLS = &tls.ConnectionState{}
		}
		recorder := httptest.NewRecorder()
		f.app.Handler().ServeHTTP(recorder, req)
		if recorder.Code != 200 || len(recorder.Result().Cookies()) != 1 || recorder.Result().Cookies()[0].Secure != c.secure {
			t.Fatal("cookie security", c, recorder.Header())
		}
	}
}

func TestNewServerInvitationWithSameNumericIDReplacesIdentity(t *testing.T) {
	first := newFixture(t, false)
	first.startAgent()
	old := first.node()
	first.stopAgent()
	before, err := os.ReadFile(first.state)
	if err != nil {
		t.Fatal(err)
	}
	second := newFixture(t, false)
	second.state = first.state
	var invited struct{ Token string }
	second.rpc("nodes.add", "", "", map[string]string{"name": "test-node"}, 200, &invited)
	second.join = invited.Token
	updated, err := json.Marshal(map[string]string{"server": second.http.AgentURL, "token": invited.Token})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second.state, updated, 0600); err != nil {
		t.Fatal(err)
	}
	second.startAgent()
	current := second.node()
	if old.ID != "1" || current.ID != "1" {
		t.Fatal(old.ID, current.ID)
	}
	after, err := os.ReadFile(second.state)
	if err != nil {
		t.Fatal(err)
	}
	nodeKey := func(data []byte) string {
		t.Helper()
		var config struct {
			Token string
		}
		if err := json.Unmarshal(data, &config); err != nil || config.Token == "" {
			t.Fatal("missing saved Agent credential", err)
		}
		return config.Token
	}
	if nodeKey(before) == nodeKey(after) {
		t.Fatal("new invitation retained the previous server credential")
	}
}
