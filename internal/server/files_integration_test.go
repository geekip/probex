package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"probex/internal/agent"
	"probex/internal/files"
	"probex/internal/protocol"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type ownerConnection struct {
	id        string
	conn      *websocket.Conn
	headers   http.Header
	replies   sync.Map // request ID to chan ownerFrame
	updates   chan json.RawMessage
	transfers chan json.RawMessage
	done      chan struct{}
}

type ownerFrame struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	Topic  string          `json:"topic"`
	Result json.RawMessage `json:"result"`
	Data   []byte          `json:"data"`
	Error  *struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (f *fixture) browserHeaders(t *testing.T) http.Header {
	t.Helper()
	f.http.cookieOnce.Do(func() { f.http.cookie = freshLogin(t, f) })
	return f.http.cookie.Clone()
}

func openFileOwner(t *testing.T, f *fixture) *ownerConnection {
	t.Helper()
	return openFileOwnerHeaders(t, f, f.browserHeaders(t))
}
func openFileOwnerHeaders(t *testing.T, f *fixture, headers http.Header) *ownerConnection {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	headers = headers.Clone()
	headers.Set("Origin", f.http.URL)
	c, _, err := websocket.Dial(ctx, strings.Replace(f.http.URL, "http", "ws", 1)+"/ws/manage", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	c.SetReadLimit(protocol.MaxMessage)
	var event ownerFrame
	if err = wsjson.Read(ctx, c, &event); err != nil || event.Type != "session" || event.ID == "" {
		cancel()
		c.CloseNow()
		t.Fatal(event, err)
	}
	o := &ownerConnection{id: event.ID, conn: c, headers: headers, updates: make(chan json.RawMessage, 128), transfers: make(chan json.RawMessage, 128), done: make(chan struct{})}
	go func() {
		defer close(o.done)
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var frame ownerFrame
			if err = json.Unmarshal(data, &frame); err != nil {
				t.Errorf("invalid management frame: %v", err)
				return
			}
			if frame.Type == "part" || frame.Type == "response" {
				ch, ok := o.replies.Load(frame.ID)
				if !ok {
					t.Errorf("unknown management reply %q", frame.ID)
					return
				}
				select {
				case ch.(chan ownerFrame) <- frame:
				case <-ctx.Done():
					return
				}
			} else {
				ch := o.transfers
				if frame.Topic != "" {
					ch = o.updates
				}
				select {
				case ch <- data:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); c.CloseNow(); <-o.done })
	return o
}

func (o *ownerConnection) rpc(t *testing.T, method, node, target string, params any, want int, result any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id := protocol.RandomID()
	frames := make(chan ownerFrame, 1)
	o.replies.Store(id, frames)
	defer o.replies.Delete(id)
	if err := wsjson.Write(ctx, o.conn, map[string]any{"id": id, "type": "request", "method": method, "node": node, "target": target, "params": params}); err != nil {
		t.Fatal(err)
	}
	var parts []byte
	for {
		select {
		case response := <-frames:
			if response.Type == "part" {
				parts = append(parts, response.Data...)
				continue
			}
			status := 200
			if response.Error != nil {
				status = response.Error.Status
			}
			if status != want {
				t.Fatalf("%s status=%d want=%d error=%+v", method, status, want, response.Error)
			}
			if target, ok := result.(*map[string]string); ok && response.Error != nil {
				*target = map[string]string{"code": response.Error.Code, "error": response.Error.Message}
			}
			if result != nil && response.Error == nil {
				if len(parts) == 0 {
					parts = response.Result
				}
				if err := json.Unmarshal(parts, result); err != nil {
					t.Fatal(err)
				}
			}
			return
		case <-o.done:
			t.Fatalf("management connection closed during %s", method)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

type fileBrowser struct {
	f           *fixture
	node, owner string
	*ownerConnection
}

func newFileBrowser(t *testing.T, f *fixture, node string) *fileBrowser {
	t.Helper()
	headers := freshLogin(t, f)
	o := openFileOwnerHeaders(t, f, headers)
	return &fileBrowser{f: f, node: node, owner: o.id, ownerConnection: o}
}
func freshLogin(t *testing.T, f *fixture) http.Header {
	t.Helper()
	req, err := http.NewRequest("POST", f.http.URL+"/api/login", strings.NewReader(fmt.Sprintf(`{"password":%q}`, f.admin)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", f.http.URL)
	req.Header.Set("Content-Type", "application/json")
	login, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer login.Body.Close()
	if login.StatusCode != 200 || len(login.Cookies()) != 1 {
		t.Fatal("login failed", login.Status)
	}
	c := login.Cookies()[0]
	return http.Header{"Cookie": {c.Name + "=" + c.Value}, "Origin": {f.http.URL}}
}
func (b *fileBrowser) socket(ctx context.Context) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx, strings.Replace(b.f.http.URL, "http", "ws", 1)+"/ws/files?file_session="+b.owner, &websocket.DialOptions{HTTPHeader: b.headers})
}
func (b *fileBrowser) open(t *testing.T, q files.Request) *websocket.Conn {
	t.Helper()
	c, _, err := b.socket(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(t.Context(), c, map[string]any{"node": b.node, "request": q}); err != nil {
		c.CloseNow()
		t.Fatal(err)
	}
	return c
}

type fileStreamEvent struct {
	Type, Code, Error string
	Reply             files.Reply
	Status            int
}

func (b *fileBrowser) exchange(t *testing.T, q files.Request, data string, want int) (files.Reply, string, string) {
	t.Helper()
	q.Length = int64(len(data))
	c := b.open(t, q)
	defer c.CloseNow()
	for len(data) > 0 {
		n := min(len(data), 32<<10)
		if err := c.Write(t.Context(), websocket.MessageBinary, []byte(data[:n])); err != nil {
			t.Fatal(err)
		}
		var ack fileStreamEvent
		if err := wsjson.Read(t.Context(), c, &ack); err != nil || ack.Type != "ack" {
			t.Fatal("upload ack", ack, err)
		}
		data = data[n:]
	}
	var output strings.Builder
	started := false
	for {
		kind, bytes, err := c.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			if !started {
				t.Fatal("received bytes before operation metadata")
			}
			output.Write(bytes)
			if err := c.Write(t.Context(), websocket.MessageText, []byte("ack")); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var event fileStreamEvent
		if err := json.Unmarshal(bytes, &event); err != nil {
			t.Fatal(err)
		}
		switch event.Type {
		case "start":
			switch q.Op {
			case "text.read", "text.save", "text.create":
				if event.Reply.Text == nil {
					t.Fatal("missing text metadata")
				}
			}
			started = true
		case "error":
			if event.Status != want || event.Code == "" || event.Error == "" {
				t.Fatalf("%s got %d/%s %s; want %d", q.Op, event.Status, event.Code, event.Error, want)
			}
			return files.Reply{}, "", event.Code
		case "done":
			if !started || want != 200 {
				t.Fatalf("unexpected file completion: %+v", event)
			}
			return event.Reply, output.String(), ""
		default:
			t.Fatalf("unexpected file event %q", event.Type)
		}
	}
}
func noUploadTemps(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		matches, err := filepath.Glob(filepath.Join(dir, ".probex-upload-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("temporary uploads retained", matches)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func (b *fileBrowser) upload(t *testing.T, req files.Request, input string, status int) files.Upload {
	t.Helper()
	reply, _, failure := b.exchange(t, req, input, status)
	if failure != "" {
		return files.Upload{}
	}
	if reply.Upload == nil {
		t.Fatalf("%s missing upload state", req.Op)
	}
	return *reply.Upload
}

func (b *fileBrowser) list(t *testing.T, path string, initial bool) (string, map[string]files.Entry) {
	t.Helper()
	reply, data, _ := b.exchange(t, files.Request{Op: "list", Path: path, Initial: initial}, "", 200)
	entries := map[string]files.Entry{}
	reader := json.NewDecoder(strings.NewReader(data))
	for {
		var entry files.Entry
		err := reader.Decode(&entry)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := entries[entry.Name]; exists {
			t.Fatal("duplicate entry", entry.Name)
		}
		entries[entry.Name] = entry
	}
	return reply.Path, entries
}

func (b *fileBrowser) denied(t *testing.T, status int) {
	t.Helper()
	conn, response, err := b.socket(t.Context())
	if conn != nil {
		conn.CloseNow()
	}
	if err == nil || response == nil || response.StatusCode != status {
		t.Fatal("file socket admission", response, err)
	}
}

func TestFilesAgentBrowseCRUDAndUploadSHA(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	b := newFileBrowser(t, f, f.node().ID)
	dir := t.TempDir()
	for i := 0; i < 220; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("entry-%03d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "z-last"), []byte("tail"), 0600); err != nil {
		t.Fatal(err)
	}
	path, entries := b.list(t, dir, false)
	last := entries["z-last"]
	if path != dir || len(entries) != 223 || entries["folder"].Type != "directory" || entries[".hidden"].Type != "file" || last.UID == nil || last.Size == nil || *last.Size != 4 {
		t.Fatal("incomplete enumeration", path, len(entries), last)
	}

	newPath := filepath.Join(dir, "new.txt")
	create := files.Request{Op: "create", Path: newPath}
	b.exchange(t, create, "", 200)
	b.exchange(t, create, "", 409)
	renamed := filepath.Join(dir, "renamed.txt")
	b.exchange(t, files.Request{Op: "rename", Path: newPath, Destination: renamed}, "", 200)
	payload := bytes.Repeat([]byte("abc\x00\xff"), 2<<20)
	begin := files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: renamed, Size: int64(len(payload))}}
	b.upload(t, begin, "", 409)
	begin.Upload.Overwrite = true
	u := b.upload(t, begin, "", 200)
	// An invalid offset on a multi-megabyte write must preserve the Agent error.
	b.upload(t, files.Request{Op: "upload.write", ID: u.ID, Offset: 1}, string(payload[:files.UploadChunk]), 409)
	other := *b
	o := openFileOwnerHeaders(t, f, b.headers)
	other.owner, other.ownerConnection = o.id, o
	other.upload(t, files.Request{Op: "upload.status", ID: u.ID}, "", 403)
	for offset := 0; offset < len(payload); {
		end := min(offset+files.UploadChunk, len(payload))
		u = b.upload(t, files.Request{Op: "upload.write", ID: u.ID, Offset: int64(offset)}, string(payload[offset:end]), 200)
		if u.Offset != int64(end) {
			t.Fatal(u)
		}
		offset = end
	}
	u = b.upload(t, files.Request{Op: "upload.status", ID: u.ID}, "", 200)
	if u.Offset != int64(len(payload)) {
		t.Fatal(u)
	}
	u = b.upload(t, files.Request{Op: "upload.commit", ID: u.ID}, "", 200)
	if u.State != "completed" {
		t.Fatal(u)
	}
	grant := newDownload(t, b.ownerConnection, b.node, renamed)
	hash := sha256.New()
	blobDownload(t, f, b.ownerConnection, b.node, grant.ID, hash, 200)
	want := sha256.Sum256(payload)
	if !bytes.Equal(hash.Sum(nil), want[:]) {
		t.Fatal("upload/download SHA mismatch")
	}
	noUploadTemps(t, dir)
	b.exchange(t, files.Request{Op: "remove", Path: renamed}, "", 200)
	b.exchange(t, files.Request{Op: "stat", Path: renamed}, "", 404)
}
func TestFilesAgentInitialUserDirectory(t *testing.T) {
	home := filepath.Join(t.TempDir(), "用户 home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	f := newFixture(t, false)
	f.startAgent()
	b := newFileBrowser(t, f, f.node().ID)
	path, _ := b.list(t, "", true)
	if path != home {
		t.Fatalf("initial directory=%q want=%q", path, home)
	}
}

func TestFilesOwnerCloseAndNodeDeleteCancelTemps(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	b := newFileBrowser(t, f, f.node().ID)
	dir := t.TempDir()
	dest := filepath.Join(dir, "old")
	if err := os.WriteFile(dest, []byte("old-content"), 0600); err != nil {
		t.Fatal(err)
	}
	begin := files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: dest, Size: 100, Overwrite: true}}
	u := b.upload(t, begin, "", 200)
	b.upload(t, files.Request{Op: "upload.write", ID: u.ID}, "new", 200)
	b.conn.CloseNow()
	noUploadTemps(t, dir)
	b.denied(t, 410)
	next := newFileBrowser(t, f, b.node)
	next.upload(t, begin, "", 200)
	f.rpc("nodes.remove", b.node, "", nil, 200, nil)
	select {
	case err := <-f.done:
		if err == nil || !strings.Contains(err.Error(), "revoked") {
			t.Fatal(err)
		}
		f.cancel()
		f.cancel = nil
	case <-time.After(3 * time.Second):
		t.Fatal("Agent did not exit")
	}
	noUploadTemps(t, dir)
	if data, err := os.ReadFile(dest); err != nil || string(data) != "old-content" {
		t.Fatal(string(data), err)
	}
}

func TestFilesStalledUploadCancellation(t *testing.T) {
	for _, mode := range []string{"owner", "upload"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, false)
			f.startAgent()
			b := newFileBrowser(t, f, f.node().ID)
			dir := t.TempDir()
			u := b.upload(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: filepath.Join(dir, "stalled"), Size: 1 << 20}}, "", 200)
			writer := b.open(t, files.Request{Op: "upload.write", ID: u.ID, Length: u.Size})
			defer writer.CloseNow()
			if err := writer.Write(t.Context(), websocket.MessageBinary, bytes.Repeat([]byte("x"), 32<<10)); err != nil {
				t.Fatal(err)
			}
			var ack fileStreamEvent
			if err := wsjson.Read(t.Context(), writer, &ack); err != nil || ack.Type != "ack" {
				t.Fatal(ack, err)
			}
			// The upload must actually be writing the temporary file when canceled.
			deadline := time.Now().Add(3 * time.Second)
			for {
				paths, err := filepath.Glob(filepath.Join(dir, ".probex-upload-*"))
				if err != nil {
					t.Fatal(err)
				}
				if len(paths) == 1 {
					info, err := os.Stat(paths[0])
					if err != nil {
						t.Fatal(err)
					}
					if info.Size() > 0 {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("initial upload chunk did not reach Agent")
				}
				time.Sleep(10 * time.Millisecond)
			}
			ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
			defer stop()
			if mode == "owner" {
				b.conn.CloseNow()
			} else {
				cancel := b.open(t, files.Request{Op: "upload.cancel", ID: u.ID})
				defer cancel.CloseNow()
				var event fileStreamEvent
				for _, want := range []string{"start", "done"} {
					if err := wsjson.Read(ctx, cancel, &event); err != nil || event.Type != want {
						t.Fatal("cancel blocked by stalled writer", event, err)
					}
				}
			}
			kind, data, err := writer.Read(ctx)
			if err == nil {
				var event fileStreamEvent
				if kind != websocket.MessageText || json.Unmarshal(data, &event) != nil || event.Type != "error" {
					t.Fatal("canceled upload returned a result")
				}
				_, _, err = writer.Read(ctx)
			}
			if err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("stalled writer remained open", err)
			}
			noUploadTemps(t, dir)
		})
	}
}
func TestFilesCookieOwnerIsolationAndLogout(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	b := newFileBrowser(t, f, f.node().ID)
	dir := t.TempDir()
	u := b.upload(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: filepath.Join(dir, "pending"), Size: 100}}, "", 200)
	b.upload(t, files.Request{Op: "upload.status", ID: u.ID}, "", 200)
	intruder := newFileBrowser(t, f, b.node)
	intruder.owner = b.owner
	intruder.denied(t, 403)
	req, err := http.NewRequest("POST", f.http.URL+"/api/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = b.headers.Clone()
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
	noUploadTemps(t, dir)
	b.denied(t, 401)
}

func TestFilesOwnerCloseInterruptsBlockedDownload(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	b := newFileBrowser(t, f, f.node().ID)
	path := filepath.Join(t.TempDir(), "sparse-download")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const size = 128 << 20
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	file.Close()
	grant := newDownload(t, b.ownerConnection, b.node, path)
	resp := attachment(t, f, b.ownerConnection, "GET", grant.ID, nil, 200)
	defer resp.Body.Close()
	b.conn.CloseNow()
	start := time.Now()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil || n >= size || time.Since(start) >= 3*time.Second {
		t.Fatal("blocked download survived owner close", n, err)
	}
}

func TestFilesTasksStayBoundToTheirNode(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	first := f.node()
	b := newFileBrowser(t, f, first.ID)
	var joined struct {
		Key string `json:"key"`
	}
	f.rpc("nodes.add", "", "", map[string]string{"name": "file-second"}, 200, &joined)
	join, err := protocol.DecodeEnrollment(joined.Key)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	state := filepath.Join(t.TempDir(), "second.json")
	go func() {
		done <- agent.Run(ctx, agent.Config{Server: f.http.NativeURL, JoinKey: joined.Key, State: state})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		var nodes []protocol.Node
		f.rpc("nodes.list", "", "", nil, 200, &nodes)
		online := false
		for _, n := range nodes {
			if n.ID == join.NodeID && n.Online {
				online = true
			}
		}
		if online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second node offline")
		}
		time.Sleep(10 * time.Millisecond)
	}
	firstDir, secondDir := t.TempDir(), t.TempDir()
	second := *b
	second.node = join.NodeID
	a := b.upload(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: filepath.Join(firstDir, "first"), Size: 3}}, "", 200)
	next := second.upload(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: filepath.Join(secondDir, "second"), Size: 3}}, "", 200)
	// A valid upload ID from another node cannot redirect writes between nodes.
	second.upload(t, files.Request{Op: "upload.write", ID: a.ID}, "aaa", 404)
	b.upload(t, files.Request{Op: "upload.write", ID: a.ID}, "aaa", 200)
	second.upload(t, files.Request{Op: "upload.write", ID: next.ID}, "bbb", 200)
	f.stopAgent()
	f.waitOffline(first.ID)
	noUploadTemps(t, firstDir)
	b.upload(t, files.Request{Op: "upload.status", ID: a.ID}, "", 409)
	next = second.upload(t, files.Request{Op: "upload.commit", ID: next.ID}, "", 200)
	if data, err := os.ReadFile(next.Path); err != nil || string(data) != "bbb" {
		t.Fatal(string(data), err)
	}
	noUploadTemps(t, secondDir)
}

func TestFilesUploadCreateConflictResponseBody(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	b := newFileBrowser(t, f, node.ID)
	path := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(path, []byte("old target"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		_, _, code := b.exchange(t, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: path, Size: 3}}, "", 409)
		if code != "exists" {
			t.Fatalf("response %d: %s", i, code)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "old target" {
		t.Fatal(string(data), err)
	}
	noUploadTemps(t, filepath.Dir(path))
}
