package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"probex/internal/server"
	"strings"
	"testing"
	"time"
)

type browserDownload struct {
	ID, Path, State, Transport string
	Size, Offset               int64
}

func newDownload(t *testing.T, owner *ownerConnection, node, path string) browserDownload {
	t.Helper()
	var d browserDownload
	owner.rpc(t, "downloads.create", node, "", map[string]string{"path": path}, 200, &d)
	return d
}
func downloadState(t *testing.T, owner *ownerConnection, id, state string) browserDownload {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		var d browserDownload
		owner.rpc(t, "downloads.status", "", id, nil, 200, &d)
		if d.State == state {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("download state=%s want=%s", d.State, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func attachment(t *testing.T, f *fixture, owner *ownerConnection, method, id string, extra http.Header, want int) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, f.http.URL+"/api/downloads/"+id+"?"+url.Values{"file_session": {owner.id}}.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = owner.headers.Clone()
	for name, values := range extra {
		req.Header[name] = values
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("download %s: status %d, want %d: %s", method, response.StatusCode, want, body)
	}
	return response
}
func blobDownload(t *testing.T, f *fixture, owner *ownerConnection, node, id string, dst io.Writer, want int) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	conn, _, err := websocket.Dial(ctx, strings.Replace(f.http.URL, "http", "ws", 1)+"/ws/files?file_session="+url.QueryEscape(owner.id), &websocket.DialOptions{HTTPHeader: owner.headers})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err = wsjson.Write(ctx, conn, map[string]any{"node": node, "request": map[string]string{"op": "download.read", "id": id}}); err != nil {
		t.Fatal(err)
	}
	var received int64
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			if _, err := dst.Write(data); err != nil {
				t.Fatal(err)
			}
			received += int64(len(data))
			if err := conn.Write(ctx, websocket.MessageText, []byte("ack")); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var frame struct {
			Type        string
			Status      int
			Code, Error string
			Reply       struct{ Length int64 }
		}
		if err = json.Unmarshal(data, &frame); err != nil {
			t.Fatal(err)
		}
		switch frame.Type {
		case "error":
			if frame.Status != want {
				t.Fatalf("blob error %s %d: %s; want %d", frame.Code, frame.Status, frame.Error, want)
			}
			return
		case "done":
			if want != 200 || received != frame.Reply.Length {
				t.Fatalf("blob bytes=%d length=%d expected status=%d", received, frame.Reply.Length, want)
			}
			return
		case "start":
		default:
			t.Fatal(frame)
		}
	}
}
func largeSource(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, (32<<20)+1); err != nil {
		t.Fatal(err)
	}
}
func TestBrowserDownloadPauseSameResponseSHAAndOwnership(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	owner := openFileOwner(t, f)
	other := openFileOwner(t, f)
	data := make([]byte, (32<<20)+1)
	for i := range data {
		data[i] = byte(i*31 + i/8191)
	}
	path := filepath.Join(t.TempDir(), "中文 download.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	task := newDownload(t, owner, node.ID, path)
	if task.Size != int64(len(data)) || task.Path != path || task.State != "queued" {
		t.Fatal(task)
	}
	response := attachment(t, f, other, "HEAD", task.ID, nil, 404)
	response.Body.Close()
	owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, &task)
	response = attachment(t, f, owner, "GET", task.ID, nil, 200)
	defer response.Body.Close()
	if response.ContentLength != int64(len(data)) || response.Header.Get("Content-Disposition") == "" ||
		response.Header.Get("Content-Type") != "application/octet-stream" || response.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(response.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatal(response.Header)
	}
	first := make(chan error, 1)
	head := make([]byte, 1)
	go func() { _, err := io.ReadFull(response.Body, head); first <- err }()
	select {
	case err := <-first:
		t.Fatal("paused download produced bytes", err)
	case <-time.After(100 * time.Millisecond):
	}
	status := downloadState(t, owner, task.ID, "paused")
	if status.Offset != 0 {
		t.Fatal(status)
	}
	owner.rpc(t, "downloads.resume", "", task.ID, nil, 200, &task)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	hash.Write(head)
	n, err := io.Copy(hash, response.Body)
	if err != nil || n+1 != int64(len(data)) {
		t.Fatal(n, err)
	}
	expected := sha256.Sum256(data)
	if !bytes.Equal(hash.Sum(nil), expected[:]) {
		t.Fatal("download bytes changed while paused")
	}
	status = downloadState(t, owner, task.ID, "completed")
	if status.Offset != int64(len(data)) {
		t.Fatal(status)
	}
	owner.rpc(t, "downloads.resume", "", task.ID, nil, 409, nil)
	response2 := attachment(t, f, owner, "GET", task.ID, nil, 409)
	response2.Body.Close()
}
func TestBrowserDownloadDisconnectCancelAndNewAttempt(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	owner := openFileOwner(t, f)
	path := filepath.Join(t.TempDir(), "large")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(512 << 20); err != nil {
		t.Fatal(err)
	}
	file.Close()
	task := newDownload(t, owner, node.ID, path)
	response := attachment(t, f, owner, "GET", task.ID, nil, 200)
	if _, err := io.ReadFull(response.Body, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, nil)
	before := downloadState(t, owner, task.ID, "paused").Offset
	time.Sleep(100 * time.Millisecond)
	after := downloadState(t, owner, task.ID, "paused").Offset
	if after-before > 32<<10 {
		t.Fatalf("paused output advanced %d bytes", after-before)
	}
	response.Body.Close()
	downloadState(t, owner, task.ID, "failed")
	owner.rpc(t, "downloads.resume", "", task.ID, nil, 409, nil)
	again := attachment(t, f, owner, "GET", task.ID, nil, 409)
	again.Body.Close()
	replacement := newDownload(t, owner, node.ID, path)
	if replacement.ID == task.ID {
		t.Fatal("retry reused ended response")
	}
	owner.rpc(t, "downloads.pause", "", replacement.ID, nil, 200, nil)
	paused := attachment(t, f, owner, "GET", replacement.ID, nil, 200)
	defer paused.Body.Close()
	owner.rpc(t, "downloads.cancel", "", replacement.ID, nil, 200, nil)
	if _, err := paused.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("cancel retained paused response")
	}
	missing := attachment(t, f, owner, "HEAD", replacement.ID, nil, 404)
	missing.Body.Close()
}
func TestBrowserDownloadMetadataEmptyChangedAndOwnerEnd(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	owner := openFileOwner(t, f)
	dir := t.TempDir()
	owner.rpc(t, "downloads.create", node.ID, "", map[string]string{"path": dir}, 415, nil)
	path := filepath.Join(dir, "empty")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	task := newDownload(t, owner, node.ID, path)
	if task.Transport != "websocket" || task.Size != 0 {
		t.Fatal(task)
	}
	attachment(t, f, owner, "GET", task.ID, nil, 404).Body.Close()
	blobDownload(t, f, owner, node.ID, task.ID, io.Discard, 200)
	blobDownload(t, f, owner, node.ID, task.ID, io.Discard, 404)
	changed := newDownload(t, owner, node.ID, path)
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	blobDownload(t, f, owner, node.ID, changed.ID, io.Discard, 409)
	huge := filepath.Join(dir, "sparse")
	file, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	const size = int64(5<<30) + 17
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	file.Close()
	task = newDownload(t, owner, node.ID, huge)
	if task.Size != size {
		t.Fatal(task.Size)
	}
	owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, nil)
	response := attachment(t, f, owner, "GET", task.ID, nil, 200)
	defer response.Body.Close()
	if response.ContentLength != size {
		t.Fatal(response.ContentLength)
	}
	owner.conn.CloseNow()
	if _, err := response.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("ended page retained paused response")
	}
}
func TestBrowserDownloadNodeDisconnectWhilePaused(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	owner := openFileOwner(t, f)
	path := filepath.Join(t.TempDir(), "source")
	largeSource(t, path)
	task := newDownload(t, owner, node.ID, path)
	owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, nil)
	response := attachment(t, f, owner, "GET", task.ID, nil, 200)
	defer response.Body.Close()
	f.stopAgent()
	downloadState(t, owner, task.ID, "failed")
	if _, err := response.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("disconnected node retained response")
	}
	owner.rpc(t, "downloads.resume", "", task.ID, nil, 409, nil)
}

func TestBrowserDownloadLogoutAndDeletedNode(t *testing.T) {
	t.Run("cookie logout", func(t *testing.T) {
		f := newFixture(t, false)
		f.startAgent()
		node := f.node()
		login, err := http.Post(f.http.URL+"/api/login", "application/json", bytes.NewBufferString(fmt.Sprintf(`{"password":%q}`, f.admin)))
		if err != nil {
			t.Fatal(err)
		}
		login.Body.Close()
		cookie := login.Cookies()[0]
		owner := openFileOwnerHeaders(t, f, http.Header{"Cookie": []string{cookie.Name + "=" + cookie.Value}})
		request := func(method, path string, body io.Reader, want int) *http.Response {
			t.Helper()
			req, err := http.NewRequest(method, f.http.URL+path, body)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(cookie)
			req.Header.Set("Origin", f.http.URL)
			req.Header.Set("X-Probex-File-Session", owner.id)
			req.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != want {
				t.Fatal(response.StatusCode, want)
			}
			return response
		}
		path := filepath.Join(t.TempDir(), "source")
		largeSource(t, path)
		task := newDownload(t, owner, node.ID, path)
		owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, nil)
		attachment := request("GET", "/api/downloads/"+task.ID, nil, 200)
		defer attachment.Body.Close()
		response := request("POST", "/api/logout", nil, 200)
		response.Body.Close()
		if _, err := attachment.Body.Read(make([]byte, 1)); err == nil {
			t.Fatal("logout retained download")
		}
		response = request("HEAD", "/api/downloads/"+task.ID, nil, 401)
		response.Body.Close()
	})
	t.Run("deleted node", func(t *testing.T) {
		f := newFixture(t, false)
		f.startAgent()
		node := f.node()
		owner := openFileOwner(t, f)
		path := filepath.Join(t.TempDir(), "source")
		largeSource(t, path)
		task := newDownload(t, owner, node.ID, path)
		owner.rpc(t, "downloads.pause", "", task.ID, nil, 200, nil)
		response := attachment(t, f, owner, "GET", task.ID, nil, 200)
		defer response.Body.Close()
		f.rpc("nodes.remove", node.ID, "", nil, 200, nil)
		select {
		case err := <-f.done:
			if err == nil {
				t.Fatal("deleted Agent must stop")
			}
			f.cancel()
			f.cancel = nil
		case <-time.After(5 * time.Second):
			t.Fatal("deleted Agent retained")
		}
		if _, err := response.Body.Read(make([]byte, 1)); err == nil {
			t.Fatal("deleted node retained download")
		}
		missing := attachment(t, f, owner, "HEAD", task.ID, nil, 404)
		missing.Body.Close()
		if _, err := os.Stat(path); err != nil {
			t.Fatal("download cleanup deleted source", err)
		}
	})
}

func TestBrowserDownloadBoundToNodeAndLogin(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true})
	f.startAgent()
	owner := openFileOwner(t, f)
	var remote protocol.Node
	deadline := time.Now().Add(5 * time.Second)
	for !remote.Online {
		f.rpc("nodes.get", "1", "", nil, 200, &remote)
		if time.Now().After(deadline) {
			t.Fatal("remote node did not connect")
		}
		if !remote.Online {
			time.Sleep(10 * time.Millisecond)
		}
	}
	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	grant := newDownload(t, owner, remote.ID, path)
	blobDownload(t, f, owner, protocol.LocalNodeID, grant.ID, io.Discard, 404)
	var body bytes.Buffer
	blobDownload(t, f, owner, remote.ID, grant.ID, &body, 200)
	if body.String() != "one" {
		t.Fatal(body.String())
	}
	largeSource(t, path)
	grant = newDownload(t, owner, remote.ID, path)
	// A valid Cookie from a second login cannot redeem this tab's attachment.
	attachment(t, f, owner, "HEAD", grant.ID, freshLogin(t, f), 403).Body.Close()
	attachment(t, f, owner, "HEAD", grant.ID, nil, 200).Body.Close()
}

func TestBrowserDownloadSizeBoundariesAndRanges(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	owner, other := openFileOwner(t, f), openFileOwner(t, f)
	file := filepath.Join(t.TempDir(), "sample.bin")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{(32 << 20) - 1, 32 << 20, (32 << 20) + 1} {
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		grant := newDownload(t, owner, node.ID, file)
		if grant.Size != size {
			t.Fatal(grant)
		}
		if size <= 32<<20 {
			if grant.Transport != "websocket" {
				t.Fatal(grant)
			}
			attachment(t, f, owner, "GET", grant.ID, nil, 404).Body.Close()
			blobDownload(t, f, other, node.ID, grant.ID, io.Discard, 404)
			hash := sha256.New()
			blobDownload(t, f, owner, node.ID, grant.ID, hash, 200)
			src, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			expected := sha256.New()
			_, err = io.Copy(expected, src)
			src.Close()
			if err != nil || !bytes.Equal(hash.Sum(nil), expected.Sum(nil)) {
				t.Fatal("file checksum", err)
			}
		} else {
			if grant.Transport != "http" {
				t.Fatal(grant)
			}
			blobDownload(t, f, owner, node.ID, grant.ID, io.Discard, 404)
			resp := attachment(t, f, owner, "GET", grant.ID, http.Header{"Range": {"bytes=5-15"}}, 206)
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || len(b) != 11 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 5-15/%d", size) {
				t.Fatal(resp.Header, len(b), err)
			}
			r := attachment(t, f, owner, "GET", grant.ID, http.Header{"Range": {fmt.Sprintf("bytes=%d-", size)}}, 416)
			r.Body.Close()
			if err := os.Truncate(file, 1); err != nil {
				t.Fatal(err)
			}
			attachment(t, f, owner, "GET", grant.ID, nil, 409).Body.Close()
		}
	}
}
