package server_test

import (
	"context"
	"probex/internal/protocol"
	"probex/internal/server"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type updateMessage struct {
	Type   string `json:"type"`
	Topic  string `json:"topic"`
	NodeID string `json:"node_id"`
	ID     string `json:"id"`
	Error  string `json:"error"`
}

func openUpdateSession(t *testing.T, f *fixture, ctx context.Context) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.http.URL, "http")+"/ws/manage", &websocket.DialOptions{
		HTTPHeader: f.browserHeaders(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	var session updateMessage
	if err := wsjson.Read(ctx, c, &session); err != nil || session.Type != "session" {
		t.Fatalf("session event = %+v, %v", session, err)
	}
	return c
}

func TestUpdateSubscriptions(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	read := func(c *websocket.Conn, want updateMessage) {
		t.Helper()
		var got updateMessage
		if err := wsjson.Read(ctx, c, &got); err != nil || got != want {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}
	send := func(c *websocket.Conn, message updateMessage) {
		t.Helper()
		if err := wsjson.Write(ctx, c, message); err != nil {
			t.Fatal(err)
		}
	}
	subscribe := func(c *websocket.Conn, scope updateMessage) {
		t.Helper()
		scope.Type = "subscribe"
		send(c, scope)
		scope.Type = "subscribed"
		read(c, scope)
	}

	first, second := openUpdateSession(t, f, ctx), openUpdateSession(t, f, ctx)
	subscribe(first, updateMessage{Topic: "nodes"})
	subscribe(first, updateMessage{Topic: "commands", NodeID: node.ID})
	subscribe(first, updateMessage{Topic: "forwards", NodeID: node.ID})
	subscribe(second, updateMessage{Topic: "nodes"})

	f.rpc("nodes.rename", node.ID, "", map[string]string{"name": "renamed"}, 200, nil)
	read(first, updateMessage{Type: "change", Topic: "nodes", ID: node.ID})
	read(second, updateMessage{Type: "change", Topic: "nodes", ID: node.ID})
	send(second, updateMessage{Type: "unsubscribe", Topic: "nodes"})
	subscribe(second, updateMessage{Topic: "forwards", NodeID: node.ID})
	f.rpc("nodes.rename", node.ID, "", map[string]string{"name": "renamed-again"}, 200, nil)
	read(first, updateMessage{Type: "change", Topic: "nodes", ID: node.ID})

	command := f.command(node.ID, "echo update", 10)
	read(first, updateMessage{Type: "change", Topic: "commands", NodeID: node.ID, ID: command.ID})
	read(first, updateMessage{Type: "change", Topic: "commands", NodeID: node.ID, ID: command.ID})
	read(first, updateMessage{Type: "output", Topic: "commands", NodeID: node.ID, ID: command.ID})
	read(first, updateMessage{Type: "change", Topic: "commands", NodeID: node.ID, ID: command.ID})
	var summary protocol.Command
	f.rpc("commands.summary", node.ID, command.ID, nil, 200, &summary)
	if summary.ID != command.ID || summary.Status != "succeeded" || len(summary.Stdout)+len(summary.Stderr) != 0 {
		t.Fatalf("command summary = %+v", summary)
	}

	var mapping server.Forward
	body := forwardBody(node.ID, freeForwardAddress(t), "127.0.0.1:1")
	f.rpc("forwards.create", "", "", body, 200, &mapping)
	notification := updateMessage{Type: "change", Topic: "forwards", NodeID: node.ID, ID: mapping.ID}
	read(first, notification)
	read(second, notification)
	var current server.Forward
	f.rpc("forwards.get", node.ID, mapping.ID, nil, 200, &current)
	if current.ID != mapping.ID || current.Status != "ready" {
		t.Fatalf("mapping = %+v", current)
	}
	var other struct{ Node protocol.Node }
	f.rpc("nodes.add", "", "", map[string]string{"name": "another"}, 200, &other)
	f.rpc("commands.summary", other.Node.ID, command.ID, nil, 404, nil)
	f.rpc("forwards.get", other.Node.ID, mapping.ID, nil, 404, nil)
	read(first, updateMessage{Type: "change", Topic: "nodes", ID: other.Node.ID})
	f.rpc("forwards.remove", "", mapping.ID, nil, 200, nil)
	read(first, notification)
	read(second, notification)
	f.rpc("forwards.get", node.ID, mapping.ID, nil, 404, nil)
}

func TestLocalUpdatesAndEnrollmentExpiry(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true, EnrollmentTTL: 300 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := openUpdateSession(t, f, ctx)
	roundTrip := func(want updateMessage) {
		t.Helper()
		request := want
		request.Type = "subscribe"
		if err := wsjson.Write(ctx, conn, request); err != nil {
			t.Fatal(err)
		}
		if err := wsjson.Read(ctx, conn, &request); err != nil || request != want {
			t.Fatalf("got %+v, %v, want %+v", request, err, want)
		}
	}
	roundTrip(updateMessage{Type: "subscribed", Topic: "commands", NodeID: protocol.LocalNodeID})
	roundTrip(updateMessage{Type: "subscribed", Topic: "forwards", NodeID: protocol.LocalNodeID})
	roundTrip(updateMessage{Type: "subscribed", Topic: "nodes"})
	var enrollment struct {
		Node protocol.Node
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "expiring"}, 200, &enrollment)
	for range 2 {
		var event updateMessage
		if err := wsjson.Read(ctx, conn, &event); err != nil || event != (updateMessage{Type: "change", Topic: "nodes", ID: enrollment.Node.ID}) {
			t.Fatalf("node creation or expiry notice = %+v, %v", event, err)
		}
	}
	var expired protocol.Node
	f.rpc("nodes.get", enrollment.Node.ID, "", nil, 200, &expired)
	if expired.Status != "expired" {
		t.Fatalf("status = %q, want expired", expired.Status)
	}
}
