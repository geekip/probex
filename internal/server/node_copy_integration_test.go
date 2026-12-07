package server_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/server"
)

func TestWebNodeCopy(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true})
	f.startAgent()
	online := func() string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var nodes []protocol.Node
			f.rpc("nodes.list", "", "", nil, 200, &nodes)
			for _, node := range nodes {
				if node.ID != protocol.LocalNodeID && node.Online {
					return node.ID
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("source Agent did not connect")
		return ""
	}
	source := online()
	b := newFileBrowser(t, f, protocol.LocalNodeID)
	from, to := t.TempDir(), t.TempDir()
	file := filepath.Join(from, "report.bin")
	destination := filepath.Join(to, "report.bin")
	data := bytes.Repeat([]byte{0, 255, 17}, files.UploadChunk/3+22)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	req := files.Request{Op: "node.copy", SourceNode: source, Path: file, Destination: to}
	reply, browserBytes, _ := b.exchange(t, req, "", 200)
	if reply.Path != filepath.Join(to, "report_1.bin") || browserBytes != "" {
		t.Fatalf("unexpected copy reply %v, browser data %d bytes", reply, len(browserBytes))
	}
	for path, want := range map[string][]byte{destination: []byte("existing"), reply.Path: data, file: data} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %v; content matched: %v", path, err, bytes.Equal(got, want))
		}
	}
	empty := filepath.Join(from, "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	req.Path = empty
	reply, _, _ = b.exchange(t, req, "", 200)
	if info, err := os.Stat(reply.Path); err != nil || info.Size() != 0 {
		t.Fatal("empty file missing", err)
	}
	req.Path = from
	if err := os.MkdirAll(filepath.Join(from, "sub", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	reply, browserBytes, _ = b.exchange(t, req, "", 200)
	if reply.Path != filepath.Join(to, filepath.Base(from)) || reply.Size != int64(len(data)) || browserBytes != "" {
		t.Fatalf("unexpected tree response: %+v", reply)
	}
	if info, err := os.Stat(filepath.Join(reply.Path, "sub", "empty")); err != nil || !info.IsDir() {
		t.Fatal("empty child directory missing", err)
	}
	if got, err := os.ReadFile(filepath.Join(reply.Path, "report.bin")); err != nil || !bytes.Equal(got, data) {
		t.Fatal("copied directory file mismatch", err)
	}
	reply, _, _ = b.exchange(t, req, "", 200)
	if reply.Path != filepath.Join(to, filepath.Base(from)+"_1") {
		t.Fatal("directory collision", reply.Path)
	}
	t.Run("shared disk with destination under source", func(t *testing.T) {
		shared := t.TempDir()
		dest := filepath.Join(shared, "d")
		if err := os.Mkdir(dest, 0755); err != nil {
			t.Fatal(err)
		}
		dirReq := files.Request{Op: "node.copy", Path: shared, Destination: dest, SourceNode: source}
		reply, _, _ := b.exchange(t, dirReq, "", 200)
		children, err := os.ReadDir(filepath.Join(reply.Path, "d"))
		if err != nil || len(children) != 0 {
			t.Fatal("copy included its own staging or published directory", children, err)
		}
	})
	if err := os.Symlink(file, filepath.Join(from, "link")); err == nil {
		req.Path = filepath.Join(from, "link")
		b.exchange(t, req, "", 415)
		req.Path = from
		b.exchange(t, req, "", 415)
		if _, err := os.Stat(filepath.Join(to, filepath.Base(from)+"_2")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published directory containing unsupported link", err)
		}
	}
	req.Path = file
	req.SourceNode = protocol.LocalNodeID
	b.exchange(t, req, "", 400)
	req.SourceNode = source
	req.Destination = destination
	b.exchange(t, req, "", 400)
	req.Destination = to
	waitStaging := func(t *testing.T) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			files, err := filepath.Glob(filepath.Join(to, ".probex-upload-*"))
			if err != nil {
				t.Fatal(err)
			}
			if len(files) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("copy did not open a staging file")
			}
			time.Sleep(time.Millisecond)
		}
	}
	t.Run("changed source", func(t *testing.T) {
		c := b.open(t, req)
		defer c.CloseNow()
		waitStaging(t)
		changedAt := time.Now().Add(-time.Hour)
		if err := os.Chtimes(req.Path, changedAt, changedAt); err != nil {
			t.Fatal(err)
		}
		var e fileStreamEvent
		if err := wsjson.Read(t.Context(), c, &e); err != nil || e.Type != "error" || e.Code != "file_changed" {
			t.Fatalf("modified source accepted: %+v %v", e, err)
		}
		noUploadTemps(t, to)
		if _, err := os.Stat(filepath.Join(to, "report_2.bin")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("modified source was published", err)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		req.Path = filepath.Join(from, "large.bin")
		fh, err := os.Create(req.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(fh.Truncate(256<<20), fh.Close()); err != nil {
			t.Fatal(err)
		}
		c := b.open(t, req)
		defer c.CloseNow()
		waitStaging(t)
		c.CloseNow()
		noUploadTemps(t, to)
		if _, err := os.Stat(filepath.Join(to, "large.bin")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("interrupted copy published destination", err)
		}
	})
	t.Run("cancel directory removes staging on destination", func(t *testing.T) {
		root, target := t.TempDir(), t.TempDir()
		big, err := os.Create(filepath.Join(root, "large"))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(big.Truncate(256<<20), big.Close()); err != nil {
			t.Fatal(err)
		}
		c := b.open(t, files.Request{Op: "node.copy", SourceNode: source, Path: root, Destination: target})
		defer c.CloseNow()
		wait := func(count int) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for {
				entries, err := os.ReadDir(target)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) == count {
					if count == 1 && !strings.HasPrefix(entries[0].Name(), ".probex-copy-") {
						t.Fatal("unexpectedly published cancelled directory", entries)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("wanted %d entries in destination, found %v", count, entries)
				}
				time.Sleep(time.Millisecond)
			}
		}
		wait(1)
		c.CloseNow()
		wait(0)
	})
	f.stopAgent()
	f.waitOffline(source)
	req.Path = file
	b.exchange(t, req, "", 409)
	if err := os.WriteFile(f.state, []byte(fmt.Sprintf(`{"server":%q,"token":%q,"enable_file_manager":false}`, f.http.AgentURL, f.join)), 0600); err != nil {
		t.Fatal(err)
	}
	f.startAgent()
	online()
	b.exchange(t, req, "", 403)
	b.node, req.SourceNode = source, protocol.LocalNodeID
	b.exchange(t, req, "", 403)
}
