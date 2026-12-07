package files

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"probex/internal/protocol"
)

// Independent blocks avoid relying on a repeatedly read source file for the
// integrity check. Only one upload chunk is retained while reading or writing.
func TestStreamingUploadAndDownloadIntegrity(t *testing.T) {
	s := newService(t)
	file := filepath.Join(t.TempDir(), "stream.bin")
	chunk := make([]byte, UploadChunk)
	const blocks = 13
	var u Upload
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: file, Size: blocks * UploadChunk}, nil, 201, &u)
	hash := sha256.New()
	for seq := range blocks {
		for i := range chunk {
			chunk[i] = byte(i*31 + (i>>11)*23 + seq)
		}
		hash.Write(chunk)
		input := Request{Op: "upload.write", ID: u.ID, Owner: "owner", Offset: int64(seq) * UploadChunk, Length: int64(len(chunk))}
		reply, got := serveNativeTest(t, s, input, bytes.NewReader(chunk), io.Discard)
		if got != 0 || reply.Failure != nil || reply.Upload == nil || reply.Upload.Offset != input.Offset+input.Length {
			t.Fatalf("chunk %d reply %+v, %d bytes", seq, reply, got)
		}
	}
	serviceRequest(t, s, "POST", "/uploads/"+u.ID+"/commit", "owner", nil, nil, 200, nil).Body.Close()
	forgotten, _ := serveNativeTest(t, s, Request{Op: "upload.cancel", ID: u.ID, Owner: "owner"}, nil, io.Discard)
	if forgotten.Failure != nil || s.uploads[u.ID] != nil {
		t.Fatalf("completed upload status retained: %+v", forgotten)
	}
	readHash := sha256.New()
	reply, n := serveNativeTest(t, s, Request{Op: "read", Path: file}, nil, readHash)
	if n != blocks*UploadChunk || reply.Length != n || !bytes.Equal(readHash.Sum(nil), hash.Sum(nil)) {
		t.Fatalf("download %d bytes, SHA-256 %x, expected %x", n, readHash.Sum(nil), hash.Sum(nil))
	}
	var middle bytes.Buffer
	part := Request{Op: "read", Path: file, Offset: UploadChunk*7 - 3, Length: 9}
	_, n = serveNativeTest(t, s, part, nil, &middle)
	if n != part.Length {
		t.Fatalf("requested %d range bytes, got %d", part.Length, n)
	}
	for j, b := range middle.Bytes() {
		off := part.Offset + int64(j)
		seq, i := off/UploadChunk, off%UploadChunk
		if b != byte(i*31+(i>>11)*23+seq) {
			t.Fatal("range content mismatch")
		}
	}
	t.Logf("%d bytes, SHA-256 %x", reply.Length, hash.Sum(nil))
}

func TestPreparedUploadReleasesHandleUntilCommitOrCancel(t *testing.T) {
	s := newService(t)
	target := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	u, err := s.createUpload("owner", UploadRequest{Path: target, Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	run := func(op string) Reply {
		reply, _ := serveNativeTest(t, s, Request{Op: op, Owner: "owner", ID: u.ID}, nil, io.Discard)
		return reply
	}
	r := run("upload.prepare")
	if r.Failure != nil || r.Upload == nil || r.Upload.State != "prepared" || s.uploads[u.ID].file != nil || !s.HasPendingUploads() {
		t.Fatalf("prepare: %+v", r)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
		t.Fatalf("uncommitted target = %q, %v", data, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	r = run("upload.commit")
	if r.Failure == nil || r.Failure.Code != "exists" {
		t.Fatalf("commit over directory: %+v", r)
	}
	if err := s.cancelOwner("owner"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil || len(entries) != 1 || entries[0].Name() != "existing" || s.HasPendingUploads() {
		t.Fatalf("cleanup: %v, %v", entries, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	u, err = s.createUpload("new-owner", UploadRequest{Path: target, Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	runNew := func(op string) {
		t.Helper()
		reply, _ := serveNativeTest(t, s, Request{Op: op, Owner: "new-owner", ID: u.ID}, nil, io.Discard)
		if reply.Failure != nil {
			t.Fatal(reply.Failure)
		}
	}
	runNew("upload.prepare")
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	runNew("upload.commit")
	info, err := os.Stat(target)
	if err != nil || info.Size() != 0 || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 || s.HasPendingUploads() {
		t.Fatalf("committed attributes: %v, %v", info, err)
	}

}

func serveNativeTest(t *testing.T, s *Service, req Request, input io.Reader, dest io.Writer) (Reply, int64) {
	t.Helper()
	c, agent := net.Pipe()
	defer c.Close()
	done := make(chan error, 1)
	go func() { defer agent.Close(); done <- s.Serve(t.Context(), agent) }()
	if err := protocol.WriteFrameJSON(c, req); err != nil {
		t.Fatal(err)
	}
	if req.Op == "upload.write" || req.Op == "batch" {
		if _, err := io.CopyN(c, input, req.Length); err != nil {
			t.Fatal(err)
		}
	}
	var r Reply
	if err := protocol.ReadFrameJSON(c, &r); err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(dest, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(fmt.Errorf("file operation %s: %w", req.Op, err))
	}
	return r, n
}
