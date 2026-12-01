package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"probex/internal/server"
)

func TestWorkspaceSocketMultiplexesFilesTerminalAndEvents(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tab, other := openUpdateSession(t, f, ctx), openUpdateSession(t, f, ctx)
	send := func(c *websocket.Conn, value any) {
		t.Helper()
		if err := wsjson.Write(ctx, c, value); err != nil {
			t.Fatal(err)
		}
	}
	type message struct {
		Type    string          `json:"type"`
		Stream  uint32          `json:"stream"`
		Frame   json.RawMessage `json:"frame"`
		ID      string          `json:"id"`
		Topic   string          `json:"topic"`
		Self    bool            `json:"self"`
		Changes []struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
		} `json:"changes"`
	}
	var terminal bytes.Buffer
	ackTerminal := true
	writeTerminalAck := func(c *websocket.Conn) {
		send(c, map[string]any{"type": "stream", "stream": 2, "frame": "ack"})
	}
	read := func(c *websocket.Conn, want func(message) bool) {
		t.Helper()
		for {
			kind, data, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.MessageBinary {
				id := binary.BigEndian.Uint32(data)
				if id == 2 {
					terminal.Write(data[4:])
					if ackTerminal {
						writeTerminalAck(c)
					}
				}
				if want(message{Type: "binary", Stream: id}) {
					return
				}
				continue
			}
			var frame message
			if err := json.Unmarshal(data, &frame); err != nil {
				t.Fatal(err)
			}
			if want(frame) {
				return
			}
		}
	}
	for _, conn := range []*websocket.Conn{tab, other} {
		send(conn, map[string]string{"type": "subscribe", "topic": "files"})
		read(conn, func(m message) bool { return m.Topic == "files" && m.Type == "subscribed" })
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "seed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	openFile := func(id int, op, path string) {
		send(tab, map[string]any{"type": "file.open", "stream": id, "frame": map[string]any{
			"node": "0", "request": map[string]string{"op": op, "path": path},
		}})
	}
	openFile(1, "list", dir)
	// Keep the file stream blocked on its first acknowledgment.
	read(tab, func(m message) bool { return m.Type == "binary" && m.Stream == 1 })
	send(tab, map[string]any{"type": "terminal.open", "stream": 2, "frame": map[string]string{"node": "0"}})
	read(tab, func(m message) bool { return bytes.Contains(m.Frame, []byte(`"term_ready"`)) && m.Stream == 2 })
	input := binary.BigEndian.AppendUint32(nil, 2)
	input = append(input, "head -c 32768 /dev/zero | tr '\\000' x; printf '\\ntunnel-%s\\n' responsive\n"...)
	ackTerminal = false
	if err := tab.Write(ctx, websocket.MessageBinary, input); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		read(tab, func(m message) bool { return m.Type == "binary" && m.Stream == 2 })
	}
	for range 2 {
		writeTerminalAck(tab)
	}
	ackTerminal = true
	send(tab, map[string]string{"type": "request", "id": "node", "method": "nodes.get", "node": "0"})
	read(tab, func(m message) bool { return m.Type == "response" && m.ID == "node" })
	if !bytes.Contains(terminal.Bytes(), []byte("tunnel-responsive")) {
		read(tab, func(m message) bool { return bytes.Contains(terminal.Bytes(), []byte("tunnel-responsive")) })
	}
	send(tab, map[string]any{"type": "stream.cancel", "stream": 1})
	read(tab, func(m message) bool { return m.Type == "stream.end" && m.Stream == 1 })
	created := filepath.Join(dir, "created")
	openFile(3, "create", created)
	for _, conn := range []*websocket.Conn{tab, other} {
		read(conn, func(m message) bool {
			return m.Topic == "files" && m.Type == "change" && m.Self == (conn == tab) &&
				len(m.Changes) == 1 && m.Changes[0].Kind == "upsert" && m.Changes[0].Path == created
		})
	}
	if _, err := os.Stat(created); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(dir, "renamed")
	var batch bytes.Buffer
	encoder := json.NewEncoder(&batch)
	for _, row := range []map[string]string{
		{"path": created, "destination": renamed},
		{"path": filepath.Join(dir, "missing"), "destination": filepath.Join(dir, "unexpected")},
	} {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	send(tab, map[string]any{"type": "file.open", "stream": 4, "frame": map[string]any{
		"node": "0", "request": map[string]any{"op": "batch", "action": "rename", "length": batch.Len()},
	}})
	if err := tab.Write(ctx, websocket.MessageBinary, append(binary.BigEndian.AppendUint32(nil, 4), batch.Bytes()...)); err != nil {
		t.Fatal(err)
	}
	read(other, func(m message) bool {
		return m.Topic == "files" && len(m.Changes) == 1 && m.Changes[0].Kind == "rename" && m.Changes[0].Path == created
	})
	read(tab, func(m message) bool { return m.Type == "binary" && m.Stream == 4 })
	send(tab, map[string]any{"type": "stream", "stream": 4, "frame": "ack"})
	read(tab, func(m message) bool { return m.Type == "stream.end" && m.Stream == 4 })
	if _, err := os.Stat(renamed); err != nil {
		t.Fatal(err)
	}
	send(tab, map[string]any{"type": "stream", "stream": 2, "frame": map[string]string{"type": "close"}})
	read(tab, func(m message) bool { return m.Type == "stream.end" && m.Stream == 2 })
	send(tab, map[string]string{"type": "request", "id": "after", "method": "nodes.get", "node": "0"})
	read(tab, func(m message) bool { return m.Type == "response" && m.ID == "after" })
}

func TestWorkspaceSocketBlobIntegrityAtSizeLimit(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true})
	payload := make([]byte, 32<<20)
	for i := range payload {
		payload[i] = byte(i ^ i>>8 ^ i>>16)
	}
	file := filepath.Join(t.TempDir(), "boundary.bin")
	if err := os.WriteFile(file, payload, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tab := openUpdateSession(t, f, ctx)
	tab.SetReadLimit(64 << 10)
	if err := wsjson.Write(ctx, tab, map[string]any{
		"type": "request", "id": "grant", "method": "downloads.create", "node": "0",
		"params": map[string]string{"path": file},
	}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Type, ID string
		Result   browserDownload
	}
	if err := wsjson.Read(ctx, tab, &response); err != nil || response.Type != "response" ||
		response.ID != "grant" || response.Result.Transport != "websocket" || response.Result.Size != int64(len(payload)) {
		t.Fatalf("download grant: %+v, %v", response, err)
	}
	if err := wsjson.Write(ctx, tab, map[string]any{
		"type": "file.open", "stream": 1,
		"frame": map[string]any{"node": "0", "request": map[string]string{"op": "download.read", "id": response.Result.ID}},
	}); err != nil {
		t.Fatal(err)
	}
	got := sha256.New()
	var length int
	for {
		kind, data, err := tab.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			if binary.BigEndian.Uint32(data) != 1 {
				t.Fatal("unexpected download stream")
			}
			length += len(data) - 4
			got.Write(data[4:])
			if err := wsjson.Write(ctx, tab, map[string]any{"type": "stream", "stream": 1, "frame": "ack"}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var frame struct {
			Type  string
			Frame struct{ Type string }
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != "stream" || frame.Frame.Type != "start" && frame.Frame.Type != "done" {
			t.Fatal(string(data))
		}
		if frame.Frame.Type == "done" {
			break
		}
	}
	want := sha256.Sum256(payload)
	if length != len(payload) || !bytes.Equal(got.Sum(nil), want[:]) {
		t.Fatalf("received %d bytes, SHA-256 %x, want %d bytes, %x", length, got.Sum(nil), len(payload), want)
	}
}
