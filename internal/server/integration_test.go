package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"probex/internal/agent"
	"probex/internal/protocol"
	"probex/internal/server"
	"strings"
	"sync"
	"testing"
	"time"
)

type testEndpoint struct {
	managementOnce sync.Once
	management     *ownerConnection
	cookieOnce     sync.Once
	cookie         http.Header
	URL, NativeURL string
	Listener       net.Listener
	Close          func()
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
	return &testEndpoint{URL: httpScheme + addr, NativeURL: nativeScheme + addr, Listener: listener,
		Close: func() { cancel(); <-done },
	}
}

func testTLS(t *testing.T) (*tls.Config, string) {
	t.Helper()
	dir := t.TempDir()
	cert, key, ca := filepath.Join(dir, "server.cert"), filepath.Join(dir, "server.key"), filepath.Join(dir, "root.crt")
	if err := server.Main([]string{"create-tls", "--hosts", "127.0.0.1", "--tls-cert", cert, "--tls-key", key, "--ca", ca}); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}}, ca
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

// Intercept independent Agent data sockets to exercise interrupted transfers.
func (f *fixture) interceptData(inspect func(net.Conn) io.Reader) {
	t := f.t
	t.Helper()
	target := f.http.Listener.Addr().String()
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proxy.Close() })
	go func() {
		for {
			client, err := proxy.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				remote, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", target)
				if err != nil {
					return
				}
				defer remote.Close()
				hello, err := protocol.ReadNativeHello(io.TeeReader(client, remote))
				if err != nil {
					return
				}
				var source io.Reader = remote
				if hello.Purpose == "data" {
					source = inspect(remote)
				}
				go func() { io.Copy(remote, client); remote.Close() }()
				io.Copy(client, source)
			}()
		}
	}()
	f.http.NativeURL = "tcp://" + proxy.Addr().String()
}

func (f *fixture) startAgent() {
	if f.join == "" {
		var created struct {
			Key string `json:"key"`
		}
		f.rpc("nodes.add", "", "", map[string]string{"name": "test-node"}, 200, &created)
		f.join = created.Key
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.done = make(chan error, 1)
	go func() {
		f.done <- agent.Run(ctx, agent.Config{Server: f.http.NativeURL, JoinKey: f.join, State: f.state})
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
	f := newFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err := agent.Run(ctx, agent.Config{Server: f.http.NativeURL, Name: "rejected", State: filepath.Join(t.TempDir(), "node.json")})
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
		Key string `json:"key"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "tls-node"}, 200, &created)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- agent.Run(ctx, agent.Config{Server: tlsServer.NativeURL, JoinKey: created.Key, State: filepath.Join(t.TempDir(), "identity.json"), CA: ca})
	}()
	n := f.node()
	if n.Name != "tls-node" {
		t.Fatalf("wrong TLS node: %+v", n)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("TLS agent did not stop")
	}
}

func TestManagementCLI(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	f.node()
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf(`{"listen":%q,"password":%q}`, f.http.Listener.Addr().String(), f.admin)), 0600); err != nil {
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
	body := fmt.Sprintf(`{"listen":"0.0.0.0:%s","tls-cert":"server.cert","tls-key":"server.key","password":"test-password"}`, port)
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
