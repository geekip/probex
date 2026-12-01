package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDirectoryLinkMetadata(t *testing.T) {
	s := newService(t)
	dir, targetDir := t.TempDir(), t.TempDir()
	targetFile := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(targetFile, []byte("target"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a-directory", "z-directory"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"d.txt", "x.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"m-directory-link": targetDir, "c-file-link": targetFile, "b-broken": filepath.Join(dir, "missing")} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" {
		if err := writeShortcut(filepath.Join(dir, "n-directory.lnk"), targetDir); err != nil {
			t.Fatal(err)
		}
	}
	_, rows := testDirectory(t, s, Request{Op: "list", Path: dir})
	all := map[string]Entry{}
	for _, row := range rows {
		all[row.Name] = row
	}
	if all["m-directory-link"].LinkTargetType != "directory" || all["c-file-link"].LinkTargetType != "file" || all["b-broken"].LinkError == "" {
		t.Fatal(rows)
	}
	if runtime.GOOS == "windows" && all["n-directory.lnk"].LinkTargetType != "directory" {
		t.Fatal(rows)
	}
	resolved, _ := testDirectory(t, s, Request{Op: "list", Path: filepath.Join(dir, "m-directory-link"), Resolve: true})
	if resolved != targetDir {
		t.Fatal(resolved)
	}
}

func TestCopyRecursiveConflictAndCancellation(t *testing.T) {
	s := newService(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.MkdirAll(filepath.Join(source, "nested", "empty"), 0750); err != nil {
		t.Fatal(err)
	}
	data := []byte("copied contents\n")
	if err := os.WriteFile(filepath.Join(source, "nested", "file.txt"), data, 0640); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "destination")
	body := map[string]string{"path": source, "destination": destination}
	serviceRequest(t, s, "POST", "/files/copy", "owner", body, nil, 201, nil).Body.Close()
	got, err := os.ReadFile(filepath.Join(destination, "nested", "file.txt"))
	if err != nil || string(got) != string(data) {
		t.Fatal(string(got), err)
	}
	if info, err := os.Stat(filepath.Join(destination, "nested", "empty")); err != nil || !info.IsDir() {
		t.Fatal(info, err)
	}
	serviceRequest(t, s, "POST", "/files/copy", "owner", body, nil, 409, nil).Body.Close()
	serviceRequest(t, s, "POST", "/files/copy", "owner", map[string]string{"path": source, "destination": filepath.Join(source, "nested", "self")}, nil, 400, nil).Body.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	target := filepath.Join(dir, "cancelled")
	if _, err := copyEntry(ctx, source, target, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".probex-copy-*"))
	if err != nil || len(leftovers) > 0 {
		t.Fatal(leftovers, err)
	}
	if err := os.WriteFile(filepath.Join(source, "nested", "file.txt"), []byte("changed"), 0640); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(filepath.Join(destination, "nested", "file.txt"))
	if err != nil || string(got) != string(data) {
		t.Fatal(string(got), err)
	}
}
