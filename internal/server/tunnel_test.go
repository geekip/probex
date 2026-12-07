package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"probex/internal/agent"
	"probex/internal/protocol"
	"probex/internal/tunnel"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func tunnelFixture(t *testing.T) (*Server, string, string, string) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	key := protocol.RandomID()
	n := nodeRow{Node: protocol.Node{Name: "stream-node", Admission: "approved", JoinMode: "request"}, KeyHash: hash(key)}
	if err := store.insertNode(&n); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, Config{Password: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, listener, nil) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		s.Close()
		store.Close()
	})
	return s, "http://" + listener.Addr().String(), n.ID, key
}
func dialTestAgent(ctx context.Context, base string, h protocol.NativeHello) (net.Conn, error) {
	dial, err := protocol.NewAgentDialer("ws"+strings.TrimPrefix(base, "http"), nil, false)
	if err != nil {
		return nil, err
	}
	return dial(ctx, h)
}

func controlPeer(t *testing.T, base, id, key string) *protocol.NativeSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	raw, err := dialTestAgent(ctx, base, protocol.NativeHello{Purpose: "agent", NodeID: id, Key: key, Name: "stream-node", Info: &protocol.Info{}})
	if err != nil {
		t.Fatal(err)
	}
	conn := protocol.NewNativeSession(raw)
	t.Cleanup(func() { conn.Close() })
	var reply protocol.Message
	if err := conn.ReadJSON(ctx, &reply); err != nil || reply.Type != "welcome" || reply.ID != id {
		t.Fatal(reply, err)
	}
	return conn
}
func dataPeer(t *testing.T, base string, hello protocol.NativeHello, want string) net.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := dialTestAgent(ctx, base, hello)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var reply protocol.Message
	err = protocol.NewNativeSession(c).ReadJSON(ctx, &reply)
	if err != nil || reply.Type != want || (want == "welcome" && reply.ID != hello.NodeID) || (want == "error" && reply.Error == "") {
		t.Fatalf("data handshake: %+v, %v", reply, err)
	}
	return c
}

func requireClosedData(t *testing.T, c net.Conn) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	_, err := c.Read(b[:])
	if err == nil {
		t.Fatal("data socket remained readable")
	}
	if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("data socket remained open", err)
	}
}

func TestIdleTerminalDataWebSocket(t *testing.T) {
	t.Parallel()
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	result := make(chan streamResult, 1)
	go func() {
		c, err := s.openStream(ctx, id, protocol.Message{Purpose: "terminal"})
		result <- streamResult{c, err}
	}()
	var open protocol.Message
	if err := control.ReadJSON(ctx, &open); err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+protocol.AgentWebSocketPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	if err := protocol.WriteNativeHello(conn, protocol.NativeHello{Purpose: "data", NodeID: id, Token: key, StreamID: open.ID, StreamPurpose: "terminal", Ticket: open.Ticket}); err != nil {
		t.Fatal(err)
	}
	var welcome protocol.Message
	if err := protocol.ReadFrameJSON(conn, &welcome); err != nil || welcome.Type != "welcome" {
		t.Fatal(welcome, err)
	}
	r := <-result
	if r.err != nil {
		t.Fatal(r.err)
	}
	t.Cleanup(func() { r.stream.Close() })
	kind, b, err := ws.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || len(b) != 0 {
		t.Fatalf("idle data socket received type=%v payload=%q err=%v", kind, b, err)
	}
}

func TestTunnelTicketBindingReplayExpiryAndCancel(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := make(chan streamResult, 1)
	go func() {
		c, e := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: "127.0.0.1:1"})
		result <- streamResult{c, e}
	}()
	var m protocol.Message
	if err := control.ReadJSON(ctx, &m); err != nil {
		t.Fatal(err)
	}
	good := protocol.NativeHello{Purpose: "data", Key: key, NodeID: id, StreamID: m.ID, StreamPurpose: m.Purpose, Ticket: m.Ticket}
	reject := func(h protocol.NativeHello) { dataPeer(t, base, h, "error") }
	wrong := good
	wrong.NodeID = "999"
	reject(wrong)
	wrong = good
	wrong.StreamPurpose = "file"
	reject(wrong)
	wrong = good
	wrong.Ticket = "wrong"
	reject(wrong)
	s.mu.Lock()
	d := s.peers[id].streams[m.ID]
	d.expires = time.Now().Add(-time.Second)
	s.mu.Unlock()
	reject(good)
	s.mu.Lock()
	d.expires = time.Now().Add(time.Second)
	s.mu.Unlock()
	c := dataPeer(t, base, good, "welcome")
	r := <-result
	if r.err != nil {
		t.Fatal(r.err)
	}
	reject(good)
	cancel()
	requireClosedData(t, c)
	r.stream.Close()
}
func TestOnlineTokenRejectsDuplicateAndPreservesStream(t *testing.T) {
	s, base, id, token := tunnelFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	control := releaseControl(t, ctx, base, token, protocol.Info{Hostname: "first"})
	result := make(chan streamResult, 1)
	go func() {
		c, e := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: "unused"})
		result <- streamResult{c, e}
	}()
	var m protocol.Message
	if err := control.ReadJSON(ctx, &m); err != nil {
		t.Fatal(err)
	}
	c := dataPeer(t, base, protocol.NativeHello{Purpose: "data", Token: token, NodeID: id, StreamID: m.ID, StreamPurpose: m.Purpose, Ticket: m.Ticket}, "welcome")
	r := <-result
	if r.err != nil {
		t.Fatal(r.err)
	}
	otherInfo := protocol.Info{Hostname: "second"}
	other, err := dialTestAgent(ctx, base, protocol.NativeHello{Purpose: "agent", Token: token, Info: &otherInfo})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	denied := readReleaseMessage(t, ctx, protocol.NewNativeSession(other), "error")
	if denied.Code != "denied" || !strings.Contains(denied.Error, "already online") {
		t.Fatal("missing online-token rejection", denied)
	}
	if err := control.WriteJSON(ctx, protocol.Message{Type: "ping"}); err != nil {
		t.Fatal(err)
	}
	readReleaseMessage(t, ctx, control, "pong")
	node, err := s.nodeWithStatus(id)
	if err != nil || !node.Online || node.Info.Hostname != "first" {
		t.Fatal("rejected connection changed the online node", node, err)
	}
	clientStream := tunnel.New(ctx, c)
	defer clientStream.Close()
	if _, err := r.stream.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	var got [2]byte
	if _, err := io.ReadFull(clientStream, got[:]); err != nil || string(got[:]) != "ok" {
		t.Fatal("original data stream interrupted", got, err)
	}
	control.Close()
	select {
	case <-r.stream.Done():
	case <-ctx.Done():
		t.Fatal("stream still open after control disconnect")
	}
	requireClosedData(t, c)
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[id] == nil })
	releaseControl(t, ctx, base, token, otherInfo)
	node, err = s.nodeWithStatus(id)
	if err != nil || !node.Online || node.Info.Hostname != "second" {
		t.Fatal("token could not be reused after disconnect", node, err)
	}
}
func TestTunnelAgentHalfCloseConcurrentAndSlowStream(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	state := filepath.Join(t.TempDir(), "identity")
	data, _ := json.Marshal(map[string]string{"server": "ws" + strings.TrimPrefix(base, "http"), "token": key})
	if err := os.WriteFile(state, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- agent.Run(ctx, agent.Config{ConfigPath: state})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for {
		s.mu.Lock()
		p := s.peers[id]
		s.mu.Unlock()
		if p != nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("agent not online")
		case <-time.After(10 * time.Millisecond):
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var servers sync.WaitGroup
	servers.Add(1)
	go func() {
		defer servers.Done()
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			servers.Add(1)
			go func() {
				defer servers.Done()
				defer c.Close()
				request, e := io.ReadAll(c)
				if e == nil {
					io.Copy(c, bytes.NewReader(bytes.Repeat(request, 10000)))
				}
			}()
		}
	}()
	// One connection deliberately has an unread response while the others finish.
	slow, err := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: listener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := slow.Write(bytes.Repeat([]byte("s"), 10000)); err != nil {
		t.Fatal(err)
	}
	if err := slow.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var clients sync.WaitGroup
	for i := 0; i < 4; i++ {
		clients.Add(1)
		go func(i int) {
			defer clients.Done()
			c, e := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: listener.Addr().String()})
			if e != nil {
				t.Error(e)
				return
			}
			defer c.Close()
			request := []byte{byte(i), 0, 255}
			if _, e = c.Write(request); e != nil {
				t.Error(e)
				return
			}
			if e = c.CloseWrite(); e != nil {
				t.Error(e)
				return
			}
			response, e := io.ReadAll(c)
			if e != nil || !bytes.Equal(response, bytes.Repeat(request, 10000)) {
				t.Errorf("stream %d response length=%d err=%v", i, len(response), e)
			}
		}(i)
	}
	clients.Wait()
	probe, cancelProbe := context.WithTimeout(ctx, time.Second)
	defer cancelProbe()
	ready, err := s.openStream(probe, id, protocol.Message{Purpose: "tcp", Target: listener.Addr().String()})
	if err != nil {
		t.Fatal("stalled data blocked a new control request", err)
	}
	ready.Close()
	slow.Close()
	cancel()
	listener.Close()
	servers.Wait()
}

func TestTunnelNodeDeleteClosesData(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan streamResult, 1)
	go func() {
		c, e := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: "unused"})
		result <- streamResult{c, e}
	}()
	var m protocol.Message
	if err := control.ReadJSON(ctx, &m); err != nil {
		t.Fatal(err)
	}
	c := dataPeer(t, base, protocol.NativeHello{Purpose: "data", Key: key, NodeID: id, StreamID: m.ID, StreamPurpose: m.Purpose, Ticket: m.Ticket}, "welcome")
	r := <-result
	if r.err != nil {
		t.Fatal(r.err)
	}
	client, err := dialAdmin(ctx, "tcp"+strings.TrimPrefix(base, "http"), "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.conn.Close()
	if err = client.call(ctx, "nodes.remove", id, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.stream.Done():
	case <-ctx.Done():
		t.Fatal("deleted node retained data stream")
	}
	requireClosedData(t, c)
	dataPeer(t, base, protocol.NativeHello{Purpose: "data", Key: key, NodeID: id, StreamID: m.ID, StreamPurpose: m.Purpose, Ticket: m.Ticket}, "error")
}
func TestTunnelSetupErrorAndCancellation(t *testing.T) {
	s, base, id, key := tunnelFixture(t)
	control := controlPeer(t, base, id, key)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := s.openStream(ctx, id, protocol.Message{Purpose: "tcp", Target: "unused"})
		result <- err
	}()
	var m protocol.Message
	if err := control.ReadJSON(ctx, &m); err != nil {
		t.Fatal(err)
	}
	if err := control.WriteJSON(ctx, protocol.Message{Type: "stream_error", ID: m.ID, Error: "connection refused"}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatal(err)
	}
	var closed protocol.Message
	if err := control.ReadJSON(ctx, &closed); err != nil || closed.Type != "stream_close" || closed.ID != m.ID {
		t.Fatal(closed, err)
	}
	pending, stop := context.WithCancel(ctx)
	go func() {
		_, err := s.openStream(pending, id, protocol.Message{Purpose: "tcp", Target: "unused"})
		result <- err
	}()
	if err := control.ReadJSON(ctx, &m); err != nil {
		t.Fatal(err)
	}
	stop()
	if err := <-result; err == nil {
		t.Fatal("cancellation returned success")
	}
	if err := control.ReadJSON(ctx, &closed); err != nil || closed.Type != "stream_close" || closed.ID != m.ID {
		t.Fatal(closed, err)
	}
	s.mu.Lock()
	count := len(s.peers[id].streams)
	s.mu.Unlock()
	if count != 0 {
		t.Fatal("pending tickets retained", count)
	}
}
func TestTunnelRejectsOldWireVersion(t *testing.T) {
	_, base, id, key := tunnelFixture(t)
	ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(base, "http")+protocol.AgentWebSocketPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	c := websocket.NetConn(t.Context(), ws, websocket.MessageBinary)
	if _, err := io.WriteString(c, protocol.NativePreface); err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrameJSON(c, protocol.NativeHello{Purpose: "agent", Version: protocol.NativeWireVersion - 1, NodeID: id, Key: key, Name: "stream-node", Info: &protocol.Info{}}); err != nil {
		t.Fatal(err)
	}
	var reply protocol.Message
	if err := protocol.ReadFrameJSON(c, &reply); err != nil || reply.Type != "error" || !strings.Contains(reply.Error, "upgrade server and client together") {
		t.Fatalf("old protocol reply: %+v, %v", reply, err)
	}
}
