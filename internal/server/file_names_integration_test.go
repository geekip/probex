package server_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"probex/internal/files"
)

func TestAgentKeepBothAndSaveAs(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	browser := newFileBrowser(t, f, f.node().ID)
	directory := t.TempDir()
	original := filepath.Join(directory, "test.txt")
	first := filepath.Join(directory, "test_1.txt")
	folder := filepath.Join(directory, "project.v1")
	for path, data := range map[string]string{original: "original", first: "occupied"} {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(folder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "child.txt"), []byte("child"), 0644); err != nil {
		t.Fatal(err)
	}
	manifest := ""
	for _, path := range []string{original, folder} {
		line, err := json.Marshal(files.BatchItem{Path: path, Destination: path})
		if err != nil {
			t.Fatal(err)
		}
		manifest += string(line) + "\n"
	}
	_, data, _ := browser.exchange(t, files.Request{Op: "batch", Action: "copy", KeepBoth: true}, manifest, 200)
	var actual []string
	for _, line := range strings.Split(strings.TrimSpace(data), "\n") {
		var row files.BatchResult
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Failure != nil {
			t.Fatalf("batch result %+v: %v", row, err)
		}
		actual = append(actual, row.Destination)
	}
	second := filepath.Join(directory, "test_2.txt")
	copiedFolder := filepath.Join(directory, "project.v1_1")
	if len(actual) != 2 || actual[0] != second || actual[1] != copiedFolder {
		t.Fatalf("actual destinations: %v", actual)
	}
	_, data, _ = browser.exchange(t, files.Request{Op: "name.available", Path: original}, "", 200)
	var name struct{ Path string }
	third := filepath.Join(directory, "test_3.txt")
	if err := json.Unmarshal([]byte(data), &name); err != nil || name.Path != third {
		t.Fatalf("suggestion %s (%v)", data, err)
	}
	text := files.Request{Op: "text.create", Path: third, Text: &files.TextOptions{Encoding: "gbk"}}
	reply, _, _ := browser.exchange(t, text, "中文\r\n", 200)
	if reply.Text == nil || reply.Text.Path != third || reply.Text.Version == "" {
		t.Fatalf("save-as metadata: %+v", reply)
	}
	if _, _, code := browser.exchange(t, text, "should not replace", 409); code != "exists" {
		t.Fatalf("expected conflict, got %q", code)
	}
	for path, want := range map[string]string{original: "original", first: "occupied", second: "original", third: "\xd6\xd0\xce\xc4\r\n", filepath.Join(copiedFolder, "child.txt"): "child"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q (%v), want %q", path, got, err, want)
		}
	}
}
