package server_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"probex/internal/files"
	"testing"
)

func TestFileLinksAgentTextTargetsAndSharedSave(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node()
	browser := newFileBrowser(t, f, node.ID)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, soft, hard := filepath.Join(dir, "目标.txt"), filepath.Join(dir, "soft"), filepath.Join(dir, "hard.txt")
	if err := os.WriteFile(target, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		hard bool
	}{{soft, false}, {hard, true}} {
		browser.exchange(t, files.Request{Op: "link.create", Path: c.path, Target: target, Hard: c.hard}, "", 200)
	}
	resolve := func(path string) files.Entry {
		t.Helper()
		_, data, _ := browser.exchange(t, files.Request{Op: "resolve", Path: path}, "", 200)
		var e files.Entry
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	entry := resolve(soft)
	if entry.Path != target || entry.Type != "file" {
		t.Fatal(entry)
	}
	var document textDocument
	document = browser.read(t, soft, "auto", 200)
	if document.Path != target || document.Text != "original\n" {
		t.Fatal(document)
	}
	original, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	document, _ = browser.save(t, soft, "edited\n", "utf-8", document.Version, false, false, 200)
	for _, path := range []string{target, hard, soft} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "edited\n" {
			t.Fatal(path, string(data), err)
		}
		info, err := os.Stat(path)
		if err != nil || !os.SameFile(original, info) {
			t.Fatal("shared identity lost", err)
		}
	}
	if _, err := os.Readlink(soft); err != nil {
		t.Fatal("save replaced symlink", err)
	}
	document = browser.read(t, hard, "auto", 200)
	if err := os.WriteFile(target, []byte("external edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	browser.save(t, hard, "stale", "utf-8", document.Version, false, false, 409)
	if data, err := os.ReadFile(target); err != nil || string(data) != "external edit\n" {
		t.Fatal(string(data), err)
	}
	// A client can edit through the alias API while the returned path identifies
	// the real document. Removing the alias must leave both hard names intact.
	browser.exchange(t, files.Request{Op: "remove", Path: soft}, "", 200)
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	entry = resolve(dir)
	if entry.Type != "directory" {
		t.Fatal(entry)
	}
}
