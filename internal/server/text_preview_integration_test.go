package server_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/server"
)

func TestBrowserRawTextPreview(t *testing.T) {
	f := newFixtureWithConfig(t, server.Config{LocalNode: true})
	b := newFileBrowser(t, f, protocol.LocalNodeID)
	dir := t.TempDir()
	path := filepath.Join(dir, "binary.txt")
	raw := "header\n\x00\xff\ntail"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, code := b.exchange(t, files.Request{Op: "text.read", Path: path}, "", 415)
	if code != "invalid_text" {
		t.Fatalf("strict text read: %q", code)
	}
	request := files.Request{Op: "text.preview", Path: path, Offset: 1}
	reply, body, _ := b.exchange(t, request, "", 200)
	if body != raw || reply.Size != int64(len(raw)) || reply.Length != reply.Size {
		t.Fatalf("preview changed the input bytes: %q, %+v", body, reply)
	}

	file, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	const suffix = "beyond preview"
	_, err = file.WriteAt([]byte(suffix), files.TextReadLimit)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	reply, body, _ = b.exchange(t, request, "", 200)
	if reply.Size != int64(files.TextReadLimit+len(suffix)) ||
		reply.Length != files.TextReadLimit || len(body) != files.TextReadLimit ||
		!strings.HasPrefix(body, raw) || strings.HasSuffix(body, suffix) {
		t.Fatalf("preview limit: size=%d, length=%d, bytes=%d", reply.Size, reply.Length, len(body))
	}
}
