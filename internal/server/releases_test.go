package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"probex/internal/protocol"
	"probex/internal/release"
	"probex/internal/tunnel"
)

func releaseControl(t *testing.T, ctx context.Context, base, token string, info protocol.Info) *protocol.NativeSession {
	t.Helper()
	raw, err := dialTestAgent(ctx, base, protocol.NativeHello{Purpose: "agent", Token: token, Info: &info})
	if err != nil {
		t.Fatal(err)
	}
	control := protocol.NewNativeSession(raw)
	t.Cleanup(func() { control.Close() })
	readReleaseMessage(t, ctx, control, "welcome")
	return control
}

func readReleaseMessage(t *testing.T, ctx context.Context, control *protocol.NativeSession, kind string) protocol.Message {
	t.Helper()
	var msg protocol.Message
	if err := control.ReadJSON(ctx, &msg); err != nil || msg.Type != kind {
		t.Fatalf("expected %s, got %+v, %v", kind, msg, err)
	}
	return msg
}

func awaitReleaseState(t *testing.T, ctx context.Context, s *Server, ready func() bool) {
	t.Helper()
	for {
		s.mu.Lock()
		ok := ready()
		s.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("waiting for release state:", ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestAgentChecksNewPublicationsAndReconnects(t *testing.T) {
	isolateReleaseTemp(t)
	s, base, id, token := tunnelFixture(t)
	const current, next, target = "1.0.0", "1.1.0", "linux-amd64"
	data := []byte("new agent")
	signingKey := releaseTestKey(t)
	c := signedAgentFixture(signingKey, target, next, "agent", data)
	previous := signedAgentFixture(signingKey, target, current, "agent", data)
	latestData := []byte("next agent binary")
	latest := signedAgentFixture(signingKey, target, "1.2.0", "agent-v2", latestData)
	var published atomic.Pointer[release.Component]
	published.Store(&previous)
	var downloads, checks atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent":
			downloads.Add(1)
			w.Write(data)
			return
		case "/agent-v2":
			downloads.Add(1)
			w.Write(latestData)
			return
		}
		checks.Add(1)
		agent := *published.Load()
		server := release.Component{Version: protocol.Version, Assets: map[string]release.Asset{target: {URL: "server"}}}
		json.NewEncoder(w).Encode(release.Manifest{Agent: agent, Server: server})
	}))
	defer source.Close()
	var err error
	s.config.releaseSource, err = release.NewSource("url", source.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.checkReleases(ctx, 15*time.Millisecond) }()
	defer func() { cancel(); <-done }()
	awaitReleaseState(t, ctx, s, func() bool { return s.agentRelease.Version == current })
	hello := protocol.Info{AgentVersion: current, UpdateTarget: target, InstallUpdates: true}
	control := releaseControl(t, ctx, base, token, hello)
	optOutToken := protocol.RandomID()
	if _, err := s.store.registerNode("opted-out", hash(optOutToken), protocol.Info{}, true, true); err != nil {
		t.Fatal(err)
	}
	optOut := hello
	optOut.UpdateDisabled = true
	disabledControl := releaseControl(t, ctx, base, optOutToken, optOut)
	ping := func(conn *protocol.NativeSession) {
		t.Helper()
		if err := conn.WriteJSON(ctx, protocol.Message{Type: "ping"}); err != nil {
			t.Fatal(err)
		}
		readReleaseMessage(t, ctx, conn, "pong")
	}
	published.Store(&c)
	offer := readReleaseMessage(t, ctx, control, "stream_open")
	if offer.Purpose != "release" || offer.Release == nil || *offer.Release != c.Offer("agent", target) {
		t.Fatalf("existing connection did not receive the new publication: %+v", offer)
	}
	// The first transfer is in progress when a second release appears.
	published.Store(&latest)
	awaitReleaseState(t, ctx, s, func() bool { return s.agentRelease.Version == latest.Version })
	ping(control)
	decline := func(offer protocol.Message) {
		t.Helper()
		if err := control.WriteJSON(ctx, protocol.Message{Type: "stream_error", ID: offer.ID, Error: "declined"}); err != nil {
			t.Fatal(err)
		}
		readReleaseMessage(t, ctx, control, "stream_close")
	}
	decline(offer)
	offer = readReleaseMessage(t, ctx, control, "stream_open")
	if offer.Release == nil || *offer.Release != latest.Offer("agent", target) {
		t.Fatalf("expected the waiting publication after the first push failed, got %+v", offer)
	}
	decline(offer)
	awaitReleaseState(t, ctx, s, func() bool { return !s.peers[id].updating })
	checkpoint := checks.Load()
	awaitReleaseState(t, ctx, s, func() bool { return checks.Load() >= checkpoint+2 })
	for _, uptime := range []uint64{42, 78} {
		if err := control.WriteJSON(ctx, protocol.Message{Type: "info", Info: &protocol.Info{Metrics: protocol.Metrics{Uptime: uptime}}}); err != nil {
			t.Fatal(err)
		}
		ping(control)
	}
	ping(disabledControl)
	node, err := s.nodeWithStatus(id)
	if err != nil || !node.Online || node.Info.AgentVersion != current || node.Info.UpdateTarget != target || !node.Info.InstallUpdates || node.Info.Uptime != 78 {
		t.Fatalf("node lost the handshake or telemetry: %+v, %v", node, err)
	}
	control.Close()
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[id] == nil })
	node, err = s.nodeWithStatus(id)
	if err != nil || node.Online || node.Info.AgentVersion != current || node.Info.UpdateTarget != target {
		t.Fatalf("offline node lost its reported version: %+v, %v", node, err)
	}
	control = releaseControl(t, ctx, base, token, hello)
	msg := readReleaseMessage(t, ctx, control, "stream_open")
	if msg.Purpose != "release" || msg.Release == nil || *msg.Release != latest.Offer("agent", target) || downloads.Load() != 2 {
		t.Fatalf("reconnect did not pick up the new release: %+v, downloads=%d", msg, downloads.Load())
	}
}

func TestSelectedAgentReleaseWaitsForIdle(t *testing.T) {
	const target, version = "linux-amd64", "1.1.0"
	payload := []byte("signed release for a busy agent")
	signingKey := releaseTestKey(t)
	component := signedAgentFixture(signingKey, target, version, "agent", payload)
	latest := signedAgentFixture(signingKey, target, "1.2.0", "agent", payload)
	missing := signedAgentFixture(signingKey, "darwin-arm64", "1.2.0", "agent", payload)
	for _, tc := range []struct {
		name   string
		stream bool
		next   release.Component
	}{{"command", false, latest}, {"stream", true, latest}, {"target removed", false, missing}} {
		t.Run(tc.name, func(t *testing.T) {
			s, base, id, key := tunnelFixture(t)
			dir := t.TempDir()
			manifest := release.Manifest{Agent: component, Server: release.Component{Version: protocol.Version, Assets: map[string]release.Asset{target: {URL: "server"}}}}
			publish := func(component release.Component) {
				t.Helper()
				manifest.Agent = component
				buf, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				// Replace the file while the periodic check is running.
				temp := filepath.Join(dir, "new.json")
				if err := os.WriteFile(temp, buf, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(temp, filepath.Join(dir, "release.json")); err != nil {
					t.Fatal(err)
				}
			}
			publish(component)
			if err := os.WriteFile(filepath.Join(dir, "agent"), payload, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			s.config.releaseSource, err = release.NewSource("local", dir, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			hello := protocol.Info{AgentVersion: "1.0.0", UpdateTarget: target, InstallUpdates: true}
			control := releaseControl(t, ctx, base, key, hello)
			var finish func()
			if !tc.stream {
				command, err := s.startCommand(id, commandInput{Command: "busy"})
				if err != nil {
					t.Fatal(err)
				}
				readReleaseMessage(t, ctx, control, "exec")
				finish = func() {
					if err := control.WriteJSON(ctx, protocol.Message{Type: "result", ID: command.ID}); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				opened := make(chan streamResult, 1)
				go func() {
					stream, err := s.openStream(ctx, id, protocol.Message{Purpose: "file"})
					opened <- streamResult{stream, err}
				}()
				msg := readReleaseMessage(t, ctx, control, "stream_open")
				client := dataPeer(t, base, protocol.NativeHello{Purpose: "data", NodeID: id, Token: key, StreamPurpose: msg.Purpose, StreamID: msg.ID, Ticket: msg.Ticket}, "welcome")
				result := <-opened
				if result.err != nil {
					t.Fatal(result.err)
				}
				finish = func() {
					go client.Close()
					result.stream.Close()
					readReleaseMessage(t, ctx, control, "stream_close")
				}
			}

			poll, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); s.checkReleases(poll, 15*time.Millisecond) }()
			defer func() { stop(); <-done }()
			awaitReleaseState(t, ctx, s, func() bool {
				entry := s.peers[id].pendingRelease
				return entry != nil && len(entry.data) > 0
			})
			publish(tc.next)
			awaitReleaseState(t, ctx, s, func() bool { return s.agentRelease.Version == "1.2.0" })
			stop()
			<-done
			// Going idle should send the selected version even with the poller stopped.
			finish()
			if _, ok := tc.next.Assets[target]; !ok {
				if err := control.WriteJSON(ctx, protocol.Message{Type: "ping"}); err != nil {
					t.Fatal(err)
				}
				readReleaseMessage(t, ctx, control, "pong")
				s.mu.Lock()
				active := s.peers[id].updating || s.peers[id].pendingRelease != nil
				s.mu.Unlock()
				if active {
					t.Fatal("the obsolete target is still queued for delivery")
				}
				return
			}
			msg := readReleaseMessage(t, ctx, control, "stream_open")
			if msg.Release == nil || *msg.Release != latest.Offer("agent", target) {
				t.Fatalf("expected the latest release selected while busy, got %+v", msg)
			}
		})
	}
}

func TestNewAgentPublicationCancelsSupersededDownload(t *testing.T) {
	isolateReleaseTemp(t)
	s, base, _, key := tunnelFixture(t)
	const target = "linux-amd64"
	signingKey := releaseTestKey(t)
	old := signedAgentFixture(signingKey, target, "1.1.0", "old", []byte("old binary"))
	newBin := []byte("new binary")
	latest := signedAgentFixture(signingKey, target, "1.2.0", "new", newBin)
	var published atomic.Bool
	started, canceled := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			close(started)
			select {
			case <-r.Context().Done():
				close(canceled)
			case <-ctx.Done():
			}
		case "/new":
			w.Write(newBin)
		default:
			agent := old
			if published.Load() {
				agent = latest
			}
			json.NewEncoder(w).Encode(release.Manifest{Agent: agent, Server: release.Component{Version: protocol.Version, Assets: map[string]release.Asset{target: {URL: "server"}}}})
		}
	}))
	defer source.Close()
	var err error
	s.config.releaseSource, err = release.NewSource("url", source.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.checkReleases(ctx, 15*time.Millisecond) }()
	defer func() { cancel(); <-done }()
	control := releaseControl(t, ctx, base, key, protocol.Info{AgentVersion: "1.0.0", UpdateTarget: target, InstallUpdates: true})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("old download did not start")
	}
	published.Store(true)
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("superseded download still holds the release cache slot")
	}
	msg := readReleaseMessage(t, ctx, control, "stream_open")
	if msg.Release == nil || *msg.Release != latest.Offer("agent", target) {
		t.Fatalf("expected the replacement after canceling the slow download, got %+v", msg)
	}
}

func TestSignedReleaseSharedAcrossAuthenticatedNodes(t *testing.T) {
	isolateReleaseTemp(t)
	s, base, firstID, firstKey := tunnelFixture(t)
	secondKey := protocol.RandomID()
	second, err := s.store.registerNode("second", hash(secondKey), protocol.Info{}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	target := "linux-amd64"
	version := "1.0.0"
	data := []byte(strings.Repeat("probex-release-fixture", 4000))
	var gets, checks atomic.Int32
	var republished atomic.Bool
	var manifest release.Manifest
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release.json" {
			checks.Add(1)
			m := manifest
			if republished.Load() {
				asset := m.Agent.Assets[target]
				asset.URL = "relocated-agent"
				m.Agent.Assets = map[string]release.Asset{target: asset}
				m.Server.Version = "0.0.0"
			}
			json.NewEncoder(w).Encode(m)
			return
		}
		if gets.Add(1) == 1 {
			http.Error(w, "temporary outage", http.StatusServiceUnavailable)
			return
		}
		w.Write(data)
	}))
	defer source.Close()
	c := signedAgentFixture(releaseTestKey(t), target, version, "agent", data)
	manifest = release.Manifest{Agent: c, Server: release.Component{Version: protocol.Version, Assets: map[string]release.Asset{"linux-amd64": {URL: "server"}}}}
	s.config.releaseSource, err = release.NewSource("url", source.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); s.checkReleases(ctx, 25*time.Millisecond) }()
	defer func() { cancel(); <-done }()
	hello := protocol.Info{AgentVersion: "0.3.0", UpdateTarget: target, InstallUpdates: true}
	first := releaseControl(t, ctx, base, firstKey, hello)
	awaitReleaseState(t, ctx, s, func() bool {
		return gets.Load() == 1 && s.peers[firstID].pendingRelease == nil
	})
	// A server-only publication and a new asset URL keep the same Agent version.
	republished.Store(true)
	checkpoint := checks.Load()
	awaitReleaseState(t, ctx, s, func() bool { return checks.Load() >= checkpoint+2 })
	if gets.Load() != 1 {
		t.Fatalf("polling retried a failed download on the same connection: %d requests", gets.Load())
	}
	// The first download failed. A new connection starts a new attempt.
	first.Close()
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[firstID] == nil })
	first = releaseControl(t, ctx, base, firstKey, hello)
	other := releaseControl(t, ctx, base, secondKey, hello)
	readRelease := func(control *protocol.NativeSession, id, key string) {
		t.Helper()
		var cmd protocol.Message
		if err := control.ReadJSON(ctx, &cmd); err != nil {
			t.Fatal(err)
		}
		want := c.Offer("agent", target)
		if cmd.Type != "stream_open" || cmd.Purpose != "release" || cmd.Release == nil || *cmd.Release != want {
			t.Fatalf("unexpected offer: %+v", cmd)
		}
		h := protocol.NativeHello{Purpose: "data", NodeID: id, Key: key, StreamPurpose: cmd.Purpose, StreamID: cmd.ID, Ticket: cmd.Ticket}
		raw := dataPeer(t, base, h, "welcome")
		stream := tunnel.New(ctx, raw)
		defer stream.Close()
		got, err := io.ReadAll(stream)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal("release transfer changed or truncated", err)
		}
		// This peer emulates installation and reconnect. It never writes a local executable.
		if err := protocol.WriteFrameJSON(stream, protocol.Message{Type: "release_installed"}); err != nil {
			t.Fatal(err)
		}
	}
	readRelease(first, firstID, firstKey)
	readRelease(other, second.ID, secondKey)
	// A manual check reads the latest manifest and uses the same verified file
	// as the automatic pushes, even through a newly created release source.
	manualSource, err := release.NewSource("url", source.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, got, err := manualRelease(ctx, manualSource, "agent", "0.3.0", target)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("manual update after automatic delivery: %v", err)
	}
	first.Close()
	other.Close()
	awaitReleaseState(t, ctx, s, func() bool { return s.peers[firstID] == nil })
	hello.AgentVersion = version
	releaseControl(t, ctx, base, firstKey, hello)
	if gets.Load() != 2 {
		t.Fatalf("expected one failed download and one shared successful download, got %d", gets.Load())
	}
}

func isolateReleaseTemp(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
}

func releaseTestKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	previous := release.PublicKey
	release.PublicKey = base64.StdEncoding.EncodeToString(public)
	t.Cleanup(func() { release.PublicKey = previous })
	return private
}

func signedAgentFixture(private ed25519.PrivateKey, target, version, url string, data []byte) release.Component {
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	c := release.Component{Version: version, Assets: map[string]release.Asset{target: {URL: url, SHA256: sum}}}
	offer := c.Offer("agent", target)
	asset := c.Assets[target]
	asset.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, offer.SigningPayload()))
	c.Assets[target] = asset
	return c
}

func TestManualServerUpdateUsesConfiguredSourceWithAutoUpdateDisabled(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.json")
	const config = `{"auto_update":{"enable":false,"release_type":"local","release_uri":"."}}`
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	asset := release.Asset{URL: "server.bin"}
	current := release.Component{Version: protocol.Version, Assets: map[string]release.Asset{target: asset}}
	for _, tc := range []struct {
		name      string
		server    release.Component
		wantError string
	}{
		{"current release", current, ""},
		{"missing target", release.Component{Version: "9999.0.0", Assets: map[string]release.Asset{"other": asset}}, "no server binary"},
		{"Agent signature on server offer", signedAgentFixture(releaseTestKey(t), target, "9999.0.0", "server.bin", []byte("candidate")), "signature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := json.Marshal(release.Manifest{Agent: current, Server: tc.server})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "release.json"), m, 0600); err != nil {
				t.Fatal(err)
			}
			err = Main([]string{"update", "--config", configPath})
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected %q, got %v", tc.wantError, err)
			}
		})
	}
	if got, err := os.ReadFile(configPath); err != nil || string(got) != config {
		t.Fatalf("manual update changed the configuration: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("unexpected service files: %v, %v", files, err)
	}
	for _, args := range [][]string{{"update", "extra"}, {"update", "--config="}, {"update", "--server", "tcp://localhost:1"}} {
		if err := Main(args); err == nil {
			t.Fatalf("unexpected accepted arguments: %q", args)
		}
	}
}

func TestManualAgentUpdateWithPollingDisabled(t *testing.T) {
	isolateReleaseTemp(t)
	s, base, id, key := tunnelFixture(t)
	if _, err := s.store.db.Exec(`INSERT INTO registration_claims(request_hash,node_id,salt) VALUES(?,?,?)`, protocol.RandomID(), id, protocol.RandomID()); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("signed agent payload"), 5000)
	const target, version = "linux-amd64", "1.1.0"
	component := signedAgentFixture(releaseTestKey(t), target, version, "agent", data)
	manifest := release.Manifest{Agent: component, Server: release.Component{
		Version: "3.2.1", Assets: map[string]release.Asset{target: {URL: "server"}},
	}}
	var manifests, binaries atomic.Int32
	var unsigned atomic.Bool
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release.json":
			manifests.Add(1)
			response := manifest
			if unsigned.Load() {
				response.Agent.Assets = map[string]release.Asset{target: {URL: "agent", SHA256: component.Assets[target].SHA256}}
			}
			json.NewEncoder(w).Encode(response)
		case "/agent":
			binaries.Add(1)
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer source.Close()
	config := defaultDiskConfig()
	config.Update.Enable, config.Update.ReleaseType, config.Update.ReleaseURI = false, "url", source.URL
	manualSource, interval, err := config.releaseSettings("")
	if err != nil || interval != 0 || manualSource == nil {
		t.Fatalf("manual update source with polling disabled: %v %v %v", manualSource, interval, err)
	}
	s.config.releaseSource = manualSource

	request := func(token, platform, current string) (protocol.Message, []byte) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		h := protocol.NativeHello{Purpose: "agent.update", Token: token, Info: &protocol.Info{AgentVersion: current, UpdateTarget: platform}}
		conn, err := dialTestAgent(ctx, base, h)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var reply protocol.Message
		if err := protocol.ReadFrameJSON(conn, &reply); err != nil {
			t.Fatal(err)
		}
		var got []byte
		if reply.Type == "release_offer" {
			if reply.Size != int64(len(data)) {
				t.Fatalf("incorrect advertised size %d", reply.Size)
			}
			got = make([]byte, reply.Size)
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatal(err)
			}
		}
		return reply, got
	}
	if r, _ := request(protocol.RandomID(), target, "1.0.0"); r.Code != "denied" || manifests.Load() != 0 {
		t.Fatalf("unauthenticated update request accessed source: %+v", r)
	}
	if r, _ := request(key, target, version); r.Type != "release_current" || r.AgentVersion != version || binaries.Load() != 0 {
		t.Fatalf("non-upgrade fetched data or replied incorrectly: %+v", r)
	}
	if r, _ := request(key, "missing-target", "1.0.0"); !strings.Contains(r.Error, "no agent binary") || binaries.Load() != 0 {
		t.Fatalf("missing platform was not diagnosed: %+v", r)
	}
	unsigned.Store(true)
	if r, _ := request(key, target, "1.0.0"); !strings.Contains(r.Error, "signature") || binaries.Load() != 0 {
		t.Fatalf("unsigned manual release was not rejected before download: %+v", r)
	}
	unsigned.Store(false)
	reply, got := request(key, target, "1.0.0")
	if reply.Type != "release_offer" || reply.Release == nil || *reply.Release != component.Offer("agent", target) || !bytes.Equal(got, data) {
		t.Fatal("requested update did not deliver the signed Agent binary")
	}
	s.mu.Lock()
	peer := s.peers[id]
	s.mu.Unlock()
	if peer != nil {
		t.Fatal("on-demand update marked an offline Agent online")
	}
	var claims int
	if err := s.store.db.QueryRow(`SELECT COUNT(*) FROM registration_claims WHERE node_id=?`, id).Scan(&claims); err != nil || claims != 1 {
		t.Fatal("on-demand update consumed a registration claim", err)
	}
	control := controlPeer(t, base, id, key)
	s.mu.Lock()
	before := s.peers[id]
	s.mu.Unlock()
	if r, _ := request(key, target, version); r.Type != "release_current" {
		t.Fatal("on-demand update during an active control session", r)
	}
	s.mu.Lock()
	after := s.peers[id]
	s.mu.Unlock()
	control.Close()
	if before == nil || after != before {
		t.Fatal("on-demand update replaced the active control connection")
	}
	if manifests.Load() != 5 {
		t.Fatalf("five authenticated manual checks fetched the manifest %d times", manifests.Load())
	}
}
