package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"probex/internal/files"
	"probex/internal/protocol"
)

type uploadFrames struct {
	input []byte
	err   string
}

func (f *uploadFrames) Read(context.Context) (websocket.MessageType, []byte, error) {
	return websocket.MessageBinary, f.input, nil
}

func (f *uploadFrames) Write(_ context.Context, _ websocket.MessageType, data []byte) error {
	var result struct{ Error string }
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	f.err = result.Error
	return nil
}

func TestFileActivityAcrossStreams(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s, err := New(store, Config{Password: "test", LocalNode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	node := protocol.LocalNodeID
	newOwner := func() *fileOwner {
		ownerCtx, end := context.WithCancel(ctx)
		return &fileOwner{ctx: ownerCtx, cancel: end, id: protocol.RandomID(), nodes: map[string]bool{}, writes: map[uploadKey]context.CancelFunc{}}
	}
	expectBusy := func(t *testing.T, want bool) {
		t.Helper()
		awaitReleaseState(t, ctx, s, func() bool {
			p := s.peers[node]
			return p != nil && len(p.streams) == 0 && p.busy() == want
		})
	}
	web := func(t *testing.T, owner *fileOwner, req files.Request, input string) {
		t.Helper()
		call, end := context.WithCancel(owner.ctx)
		defer end()
		f := &uploadFrames{input: []byte(input)}
		s.serveWebFile(call, end, owner, f, node, req)
		if f.err != "" {
			t.Fatal(req.Op, f.err)
		}
	}
	t.Run("upload", func(t *testing.T) {
		for _, action := range []string{"commit", "cancel", "owner disconnect"} {
			owner := newOwner()
			id, path := protocol.RandomID(), filepath.Join(dir, action)
			web(t, owner, files.Request{Op: "upload.begin", Upload: &files.UploadRequest{ID: id, Path: path, Size: 2}}, "")
			expectBusy(t, true)
			web(t, owner, files.Request{Op: "upload.write", ID: id, Length: 1}, "a")
			expectBusy(t, true)
			if action == "commit" {
				web(t, owner, files.Request{Op: "upload.write", ID: id, Offset: 1, Length: 1}, "b")
				web(t, owner, files.Request{Op: "upload.commit", ID: id}, "")
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "ab" {
					t.Fatal(data, err)
				}
			} else if action == "cancel" {
				web(t, owner, files.Request{Op: "upload.cancel", ID: id}, "")
			}
			if action != "owner disconnect" {
				expectBusy(t, false)
			}
			s.endFileOwner(owner)
			expectBusy(t, false)
		}
	})
	t.Run("download grants and ranges", func(t *testing.T) {
		owner := newOwner()
		defer s.endFileOwner(owner)
		path := filepath.Join(dir, "download")
		if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
		grant, err := s.grantDownload(ctx, owner, node, path)
		if err != nil {
			t.Fatal(err)
		}
		expectBusy(t, false)
		task := s.downloads[grant.ID]
		for _, method := range []string{"HEAD", "GET"} {
			req := httptest.NewRequest(method, "/download", nil)
			req.Header.Set("Range", "bytes=0-0")
			w := httptest.NewRecorder()
			s.serveDownloadRange(ctx, w, req, task, grant)
			if w.Code != 206 || (method == "GET" && w.Body.String() != "a") {
				t.Fatal(w.Code, w.Body.String())
			}
			expectBusy(t, false)
		}
		stale := &downloadTask{owner: owner, peer: &peer{}}
		w := httptest.NewRecorder()
		s.serveDownloadRange(ctx, w, httptest.NewRequest("GET", "/download", nil), stale, grant)
		if w.Code != 502 {
			t.Fatalf("stale grant reached another Agent session: %d", w.Code)
		}
	})
	t.Run("copy session", func(t *testing.T) {
		client, remote := net.Pipe()
		conn := protocol.NewNativeSession(client)
		defer conn.Close()
		go func() {
			defer remote.Close()
			s.serveCopyFiles(ctx, protocol.NewNativeSession(remote), protocol.NativeHello{NodeID: node})
		}()
		var hello protocol.Message
		if err := conn.ReadJSON(ctx, &hello); err != nil || hello.Type != "welcome" {
			t.Fatal(hello, err)
		}
		expectBusy(t, false)
		c := &copyClient{ctx: ctx, conn: conn, node: protocol.Node{ID: node}}
		if _, _, err := c.stat(dir); err != nil {
			t.Fatal(err)
		}
		expectBusy(t, true)
		conn.Close()
		expectBusy(t, false)
	})
}
