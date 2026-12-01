package files

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"probex/internal/protocol"
)

func testDirectory(t *testing.T, s *Service, req Request) (string, []Entry) {
	t.Helper()
	var body bytes.Buffer
	reply, _ := serveNativeTest(t, s, req, nil, &body)
	if reply.Failure != nil || reply.Length != -1 {
		t.Fatal(reply)
	}
	var rows []Entry
	scanner := bufio.NewScanner(&body)
	for scanner.Scan() {
		var e Entry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, e)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return reply.Path, rows
}

func TestSingleDirectoryRequestTenThousandEntries(t *testing.T) {
	dir := t.TempDir()
	files := newService(t)
	for i := range 10000 {
		name := fmt.Sprintf("f-%05d", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path, rows := testDirectory(t, files, Request{Op: "list", Path: dir})
	if path != dir || len(rows) != 10000 {
		t.Fatalf("directory %q returned %d entries", path, len(rows))
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if seen[row.Name] || row.Path != filepath.Join(dir, row.Name) || row.Size == nil || *row.Size != 1 || row.Modified == nil || row.Type != "file" {
			t.Fatal(row)
		}
		seen[row.Name] = true
	}
	for i := range 10000 {
		if !seen[fmt.Sprintf("f-%05d", i)] {
			t.Fatalf("missing entry %d", i)
		}
	}
}

func TestBatchPerItemResultsAndInterruptedSubmission(t *testing.T) {
	dir := t.TempDir()
	files := newService(t)
	exists := filepath.Join(dir, "exists")
	if err := os.WriteFile(exists, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	first, last := filepath.Join(dir, "first"), filepath.Join(dir, "last")
	items := []BatchItem{{Path: first}, {Path: exists}, {Path: last}}
	var manifest bytes.Buffer
	for _, item := range items {
		if err := json.NewEncoder(&manifest).Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	var response bytes.Buffer
	reply, _ := serveNativeTest(t, files, Request{Op: "batch", Action: "mkdir", Length: int64(manifest.Len())}, &manifest, &response)
	if reply.Failure != nil {
		t.Fatal(reply)
	}
	rows := json.NewDecoder(&response)
	for i, item := range items {
		var row BatchResult
		if err := rows.Decode(&row); err != nil || row.Path != item.Path || (i == 1) != (row.Failure != nil) {
			t.Fatal(row, err)
		}
		if i == 1 && row.Failure.Code != "exists" {
			t.Fatal(row)
		}
	}
	for _, p := range []string{first, last} {
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			t.Fatal(p, err)
		}
	}
	path := filepath.Join(dir, "must-not-exist")
	body, _ := json.Marshal(BatchItem{Path: path})
	c, node := net.Pipe()
	done := make(chan error, 1)
	go func() { defer node.Close(); done <- files.Serve(t.Context(), node) }()
	if err := protocol.WriteFrameJSON(c, Request{Op: "batch", Action: "mkdir", Length: int64(len(body) + 16)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(append(body, '\n')); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(path, err)
	}
}

func TestBatchCopyMoveStatAndRemove(t *testing.T) {
	dir := t.TempDir()
	files := newService(t)
	left := filepath.Join(dir, "file")
	right := filepath.Join(dir, "copy")
	missing := filepath.Join(dir, "missing")
	renamed := filepath.Join(dir, "moved")
	if err := os.WriteFile(left, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(action string, items ...BatchItem) []BatchResult {
		t.Helper()
		var body, reply bytes.Buffer
		for _, i := range items {
			if err := json.NewEncoder(&body).Encode(i); err != nil {
				t.Fatal(err)
			}
		}
		header, _ := serveNativeTest(t, files, Request{Op: "batch", Action: action, Length: int64(body.Len())}, &body, &reply)
		if header.Failure != nil {
			t.Fatal(header.Failure)
		}
		dec := json.NewDecoder(&reply)
		out := make([]BatchResult, len(items))
		for i := range out {
			if err := dec.Decode(&out[i]); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	result := run("copy", BatchItem{Path: missing, Destination: right}, BatchItem{Path: left, Destination: right})
	if result[0].Failure == nil || result[0].Failure.Code != "not_found" || result[1].Failure != nil {
		t.Fatal(result)
	}
	result = run("rename", BatchItem{Path: right, Destination: left}, BatchItem{Path: right, Destination: renamed})
	if result[0].Failure == nil || result[0].Failure.Code != "exists" || result[1].Failure != nil {
		t.Fatal(result)
	}
	result = run("stat", BatchItem{Path: dir}, BatchItem{Path: renamed}, BatchItem{Path: missing})
	if result[0].Type != "directory" || result[1].Type != "file" || result[2].Type != "" || result[2].Failure != nil {
		t.Fatal(result)
	}
	data, err := os.ReadFile(renamed)
	if err != nil || string(data) != "original" {
		t.Fatal(string(data), err)
	}
	result = run("remove", BatchItem{Path: missing}, BatchItem{Path: renamed})
	if result[0].Failure == nil || result[1].Failure != nil {
		t.Fatal(result)
	}
	if _, err := os.Stat(renamed); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
