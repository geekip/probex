package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"probex/internal/agent"
	"probex/internal/protocol"
	"probex/internal/server"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type testEndpoint struct {
	managementOnce           sync.Once
	management               *ownerConnection
	cookieOnce               sync.Once
	cookie                   http.Header
	URL, NativeURL, AgentURL string
	Listener                 net.Listener
	Close                    func()
}

func startEndpoint(t *testing.T, app *server.Server, address string, config *tls.Config) *testEndpoint {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := app.Serve(ctx, listener, config); err != nil {
			t.Errorf("serve test endpoint: %v", err)
		}
	}()
	httpScheme, nativeScheme := "http://", "tcp://"
	if config != nil {
		httpScheme, nativeScheme = "https://", "tls://"
	}
	addr := listener.Addr().String()
	return &testEndpoint{URL: httpScheme + addr, NativeURL: nativeScheme + addr, AgentURL: strings.Replace(httpScheme, "http", "ws", 1) + addr, Listener: listener,
		Close: func() { cancel(); <-done },
	}
}

func testTLS(t *testing.T) (*tls.Config, string) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	ts.Close()
	ca := filepath.Join(t.TempDir(), "server.cert")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	return ts.TLS, ca
}

type fixture struct {
	t                  *testing.T
	store              *server.Store
	app                *server.Server
	http               *testEndpoint
	join, admin, state string
	cancel             context.CancelFunc
	done               chan error
}

func newFixture(t *testing.T, allowRegistration bool) *fixture {
	t.Helper()
	return newFixtureWithConfig(t, server.Config{AllowRegistration: allowRegistration})
}
func newFixtureWithConfig(t *testing.T, config server.Config) *fixture {
	t.Helper()
	dir := t.TempDir()
	store, err := server.OpenStore(filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, store: store, admin: protocol.RandomID(), state: filepath.Join(dir, "node.json")}
	config.Password = f.admin
	f.app, err = server.New(store, config)
	if err != nil {
		t.Fatal(err)
	}
	f.http = startEndpoint(t, f.app, "127.0.0.1:0", nil)
	t.Cleanup(func() {
		f.stopAgent()
		f.app.Close()
		f.http.Close()
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

func (e *testEndpoint) dialAgent(ctx context.Context, hello protocol.NativeHello) (net.Conn, error) {
	dial, err := protocol.NewAgentDialer(e.AgentURL, nil, false)
	if err != nil {
		return nil, err
	}
	return dial(ctx, hello)
}

// Intercept the Agent's data WebSockets to exercise interrupted transfers.
func (f *fixture) interceptData(onData func(net.Conn)) {
	dial, err := protocol.NewAgentDialer(f.http.AgentURL, nil, false)
	if err != nil {
		f.t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		client := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
		hello, err := protocol.ReadNativeHello(client)
		if err != nil {
			return
		}
		remote, err := dial(r.Context(), hello)
		if err != nil {
			return
		}
		defer remote.Close()
		if hello.Purpose == "data" {
			onData(remote)
		}
		go func() { io.Copy(remote, client); remote.Close() }()
		io.Copy(client, remote)
	}))
	f.t.Cleanup(proxy.Close)
	f.http.AgentURL = "ws" + strings.TrimPrefix(proxy.URL, "http")
}

func writeAgentConfig(t *testing.T, path, serverURL, token string) agent.Config {
	t.Helper()
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"server":%q,"token":%q}`, serverURL, token)), 0600); err != nil {
		t.Fatal(err)
	}
	return agent.Config{ConfigPath: path}
}

func (f *fixture) startAgent() {
	if f.join == "" {
		var created struct {
			Token string `json:"token"`
		}
		f.rpc("nodes.add", "", "", map[string]string{"name": "test-node"}, 200, &created)
		f.join = created.Token
		writeAgentConfig(f.t, f.state, f.http.AgentURL, f.join)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.done = make(chan error, 1)
	go func() {
		f.done <- agent.Run(ctx, agent.Config{ConfigPath: f.state})
	}()
}
func (f *fixture) stopAgent() {
	if f.cancel != nil {
		f.cancel()
		select {
		case err := <-f.done:
			if err != nil {
				f.t.Error(err)
			}
		case <-time.After(5 * time.Second):
			f.t.Error("agent did not stop")
		}
		f.cancel = nil
	}
}
func (f *fixture) rpc(method, node, target string, params any, want int, result any) {
	f.t.Helper()
	f.http.managementOnce.Do(func() { f.http.management = openFileOwner(f.t, f) })
	f.http.management.rpc(f.t, method, node, target, params, want, result)
}
func (f *fixture) node() protocol.Node {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var nodes []protocol.Node
		f.rpc("nodes.list", "", "", nil, 200, &nodes)
		if len(nodes) == 1 && nodes[0].Online {
			return nodes[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatal("node did not connect")
	return protocol.Node{}
}
func (f *fixture) waitOffline(id string) {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var node protocol.Node
		f.rpc("nodes.get", id, "", nil, 200, &node)
		if !node.Online {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatal("server still reports the previous connection online")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func (f *fixture) command(id, text string, timeout int) protocol.Command {
	f.t.Helper()
	var c protocol.Command
	f.rpc("commands.start", id, "", map[string]any{"command": text, "timeout_seconds": timeout}, 200, &c)
	return c
}
func (f *fixture) wait(c protocol.Command) protocol.Command {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		f.rpc("commands.get", "", c.ID, nil, 200, &c)
		if protocol.Terminal(c.Status) {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatal("command did not finish")
	return c
}

func TestAgentLifecycleAndCommands(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	n := f.node()
	if n.Info.Hostname == "" || n.Info.Arch == "" || n.Info.MemoryTotal == nil {
		t.Fatalf("missing device information: %+v", n.Info)
	}
	c := f.wait(f.command(n.ID, "printf hello; printf error >&2; exit 7", 5))
	if c.Status != "failed" || c.ExitCode == nil || *c.ExitCode != 7 || string(c.Stdout) != "hello" || string(c.Stderr) != "error" {
		t.Fatalf("bad command result: %+v", c)
	}
	c = f.wait(f.command(n.ID, "printf success", 5))
	if c.Status != "succeeded" || string(c.Stdout) != "success" {
		t.Fatalf("bad success: %+v", c)
	}
	c = f.command(n.ID, "sleep 30", 1)
	f.rpc("commands.start", n.ID, "", map[string]any{"command": "echo duplicate"}, 409, nil)
	c = f.wait(c)
	if c.Status != "timed_out" {
		t.Fatalf("expected timeout: %+v", c)
	}
	c = f.wait(f.command(n.ID, "head -c 300000 /dev/zero", 5))
	if !c.Truncated || len(c.Stdout) != protocol.MaxOutput || c.Status != "succeeded" {
		t.Fatalf("bad truncation: status=%s, size=%d, flag=%v", c.Status, len(c.Stdout), c.Truncated)
	}
	f.stopAgent()
	f.waitOffline(n.ID)
	f.startAgent()
	again := f.node()
	if again.ID != n.ID {
		t.Fatal("identity changed on reconnect")
	}
	c = f.command(n.ID, "sleep 30", 30)
	f.stopAgent()
	c = f.wait(c)
	if c.Status != "unknown" {
		t.Fatalf("disconnect result=%s", c.Status)
	}
	var history []protocol.Command
	f.rpc("commands.history", n.ID, "", nil, 200, &history)
	if len(history) != 5 {
		t.Fatalf("history length=%d", len(history))
	}
	f.startAgent()
	f.node()
	f.rpc("nodes.remove", n.ID, "", nil, 200, nil)
	select {
	case err := <-f.done:
		if err == nil {
			t.Fatal("revoked agent should report rejection")
		}
		f.cancel()
		f.cancel = nil
	case <-time.After(5 * time.Second):
		t.Fatal("revoked agent kept running")
	}
	f.rpc("nodes.get", n.ID, "", nil, 404, nil)
}

func TestLoginAndOrigin(t *testing.T) {
	f := newFixture(t, false)
	resp, err := http.Get(f.http.URL + "/api/downloads/test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("unauthenticated API allowed")
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	post := func(path, origin, body string, want int) {
		t.Helper()
		req, err := http.NewRequest("POST", f.http.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: %d instead of %d", path, resp.StatusCode, want)
		}
	}
	post("/api/login", f.http.URL, `{"password":"bad"}`, 401)
	post("/api/login", "https://evil.example", `{"password":"`+f.admin+`"}`, 403)
	post("/api/login", f.http.URL, `{"password":"`+f.admin+`"}`, 200)
	post("/api/login", f.http.URL, `{"token":"`+f.admin+`"}`, 400)
	resp, err = client.Get(f.http.URL + "/api/downloads/test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 410 {
		t.Fatal("session not established")
	}
	post("/api/logout", strings.Replace(f.http.URL, "http:", "https:", 1), `{}`, 403)
	post("/api/logout", "https://evil.example", `{}`, 403)
	post("/api/logout", f.http.URL, `{}`, 200)
	resp, err = client.Get(f.http.URL + "/api/downloads/test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("logout did not revoke session")
	}
}

func TestAgentTLSAndInvalidRegistration(t *testing.T) {
	if path := os.Getenv("PROBEX_TEST_TLS_AGENT_CONFIG"); path != "" {
		if err := agent.Main([]string{"--config", path}); err != nil {
			t.Fatal(err)
		}
		return
	}
	f := newFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err := agent.Run(ctx, writeAgentConfig(t, f.state, f.http.AgentURL, ""))
	cancel()
	if err == nil {
		t.Fatal("invalid registration should fail permanently before context timeout")
	}
	var nodes []protocol.Node
	f.rpc("nodes.list", "", "", nil, 200, &nodes)
	if len(nodes) != 0 {
		t.Fatal("rejected node was registered")
	}
	config, ca := testTLS(t)
	tlsServer := startEndpoint(t, f.app, "127.0.0.1:0", config)
	defer tlsServer.Close()
	var created struct {
		Token string `json:"token"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "tls-node"}, 200, &created)
	// System roots are cached process-wide. Start a fresh Agent with a test trust store.
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"server":%q,"token":%q,"verify_tls":true,"auto_update":false}`, tlsServer.AgentURL, created.Token)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgentTLSAndInvalidRegistration$")
	child.Env = append(os.Environ(), "PROBEX_TEST_TLS_AGENT_CONFIG="+path, "SSL_CERT_FILE="+ca)
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() { cancel(); child.Wait() }()
	if n := f.node(); n.Name != "tls-node" {
		t.Fatalf("wrong TLS node: %+v", n)
	}
}

func TestManagementCLI(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	f.node()
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf(`{"listen":%q,"security":{"password":%q}}`, f.http.Listener.Addr().String(), f.admin)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBEX_PASSWORD", "")
	options := []string{"--config", configPath}
	run := func(action string, extra ...string) (string, error) {
		t.Helper()
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		original := os.Stdout
		os.Stdout = writer
		err = server.Main(append(append([]string{action}, options...), extra...))
		os.Stdout = original
		writer.Close()
		output, readErr := io.ReadAll(reader)
		reader.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(output), err
	}
	out, err := run("list")
	if err != nil || !strings.Contains(out, "test-node\tonline") {
		t.Fatal("list CLI", out, err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "exec-stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	originalStderr := os.Stderr
	os.Stderr = stderr
	out, err = run("exec", "--client", "test-node", "--command", "printf cli-output; printf 'cli-error\\n' >&2; exit 7")
	os.Stderr = originalStderr
	commandStderr, readErr := os.ReadFile(stderr.Name())
	if readErr != nil || string(commandStderr) != "cli-error\nexit status 7\n" {
		t.Fatalf("exec stderr = %q, error %v", commandStderr, readErr)
	}
	var remoteExit *protocol.ExitError
	if out != "cli-output" || !errors.As(err, &remoteExit) || remoteExit.Code != 7 {
		t.Fatal("exec CLI", out, err)
	}
	out, err = run("remove", "--client", "test-node")
	if err != nil || !strings.Contains(out, "removed test-node") {
		t.Fatal("remove CLI", out, err)
	}
	select {
	case <-f.done:
		f.cancel()
		f.cancel = nil
	case <-time.After(3 * time.Second):
		t.Fatal("remove CLI did not disconnect agent")
	}
}

func TestAgentEndpointWithWebDisabled(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{DisableWeb: true, AllowRegistration: true, AutoApprove: true})
	for _, path := range []string{"/", "/login", "/node/0"} {
		resp, err := http.Get(f.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("disabled web page %s returned HTTP %d", path, resp.StatusCode)
		}
	}
	hello := protocol.NativeHello{Purpose: "register", RegistrationID: protocol.RandomID(), Info: &protocol.Info{}}
	for _, tc := range []struct {
		name      string
		websocket bool
		hello     protocol.NativeHello
		want      string
	}{
		{"register over WebSocket", true, hello, "registration"},
		{"register over native TCP", false, hello, "error"},
		{"admin over Agent WebSocket", true, protocol.NativeHello{Purpose: "admin", Key: f.admin}, "error"},
		{"admin file over Agent WebSocket", true, protocol.NativeHello{Purpose: "admin.file", Key: f.admin}, "error"},
		{"admin over native TCP", false, protocol.NativeHello{Purpose: "admin", Key: f.admin}, "welcome"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var c net.Conn
			var err error
			if tc.websocket {
				c, err = f.http.dialAgent(ctx, tc.hello)
			} else {
				c, err = protocol.DialNative(ctx, f.http.NativeURL, nil, tc.hello)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var reply protocol.Message
			if err := protocol.NewNativeSession(c).ReadJSON(ctx, &reply); err != nil || reply.Type != tc.want || (reply.Type == "error" && reply.Code != "denied") || (reply.Type == "registration" && reply.Token == "") {
				t.Fatalf("unexpected reply %+v (%v)", reply, err)
			}
		})
	}
}

func TestAgentTCPMode(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{AgentTCP: true})
	ws, resp, err := websocket.Dial(t.Context(), f.http.AgentURL+protocol.AgentWebSocketPath, nil)
	if ws != nil {
		ws.CloseNow()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unexpected Agent WebSocket upgrade in TCP mode: %v (%v)", resp, err)
	}
	// The CLI and the Agent share the raw listener. The browser still uses HTTP.
	var invite struct{ Token string }
	f.rpc("nodes.add", "", "", map[string]string{"name": "tcp-node"}, 200, &invite)
	agentCtx, cancel := context.WithCancel(t.Context())
	f.cancel = cancel
	f.done = make(chan error, 1)
	cfg := writeAgentConfig(t, f.state, f.http.NativeURL, invite.Token)
	go func() {
		f.done <- agent.Run(agentCtx, cfg)
	}()
	n := f.node()
	if n.Name != "tcp-node" {
		t.Fatal(n)
	}
	got := f.wait(f.command(n.ID, "printf tcp-node-ok", 5))
	if string(got.Stdout) != "tcp-node-ok" {
		t.Fatal(got)
	}
	c, err := protocol.DialNative(t.Context(), f.http.NativeURL, nil, protocol.NativeHello{Purpose: "admin", Key: f.admin})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var reply protocol.Message
	if err := protocol.NewNativeSession(c).ReadJSON(t.Context(), &reply); err != nil || reply.Type != "welcome" {
		t.Fatal(reply, err)
	}
}

// An upgraded socket waiting for a hello is no longer owned by net/http.
func TestStoppingIngressClosesIdleAgentWebSocket(t *testing.T) {
	f := newFixture(t, false)
	ws, _, err := websocket.Dial(t.Context(), f.http.AgentURL+protocol.AgentWebSocketPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	f.http.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for err == nil {
		_, _, err = ws.Read(ctx)
	}
	if ctx.Err() != nil {
		t.Fatal("idle Agent socket survived ingress shutdown")
	}
}

func TestManagementCLIDerivesNativeTLSFromConfig(t *testing.T) {
	t.Setenv("PROBEX_PASSWORD", "")
	tlsConfig, ca := testTLS(t)
	dir := filepath.Dir(ca)
	store, err := server.OpenStore(filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app, err := server.New(store, server.Config{Password: "test-password", DisableWeb: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	endpoint := startEndpoint(t, app, "127.0.0.1:0", tlsConfig)
	defer endpoint.Close()
	_, port, err := net.SplitHostPort(endpoint.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	body := fmt.Sprintf(`{"listen":"0.0.0.0:%s","tls":{"enable":true,"cert":"server.cert","key":"server.key"},"security":{"password":"test-password"}}`, port)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := server.Main([]string{"list", "--config", path}); err != nil {
		t.Fatal(err)
	}
	plaintext := "tcp://" + endpoint.Listener.Addr().String()
	err = server.Main([]string{"list", "--config", path, "--server", plaintext})
	if err == nil || !strings.Contains(err.Error(), "management handshake with "+plaintext) {
		t.Fatalf("expected handshake diagnostic for the explicit endpoint, got %v", err)
	}
	if err := server.Main([]string{"list", "--config", path, "--server", endpoint.NativeURL, "--ca", ca}); err != nil {
		t.Fatal(err)
	}
}

func TestClientReconnectsToRestartedServer(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	before := f.node()
	c := f.wait(f.command(before.ID, "printf persisted-before-restart", 5))
	address := f.http.Listener.Addr().String()
	f.app.Close()
	f.http.Close()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := server.OpenStore(filepath.Join(filepath.Dir(f.state), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	f.store = store
	f.app, err = server.New(store, server.Config{Password: f.admin})
	if err != nil {
		t.Fatal(err)
	}
	f.http = startEndpoint(t, f.app, address, nil)
	after := f.node()
	if after.ID != before.ID {
		t.Fatal("automatic reconnect changed node identity")
	}
	var history protocol.Command
	f.rpc("commands.get", "", c.ID, nil, 200, &history)
	if string(history.Stdout) != "persisted-before-restart" {
		t.Fatal("history lost across server restart")
	}
}

func TestLongCommandKeepsHeartbeatAndReports(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	c := f.command(node.ID, "sleep 35; printf long-complete", 40)
	deadline := time.Now().Add(40 * time.Second)
	reported := false
	for time.Now().Before(deadline) {
		var current protocol.Node
		f.rpc("nodes.get", node.ID, "", nil, 200, &current)
		if current.Online && current.Info.CollectedAt.After(node.Info.CollectedAt.Add(20*time.Second)) {
			reported = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !reported {
		t.Fatal("device report blocked during long command")
	}
	c = f.wait(c)
	if c.Status != "succeeded" || string(c.Stdout) != "long-complete" {
		t.Fatalf("long command interrupted heartbeat: %+v", c)
	}
}
