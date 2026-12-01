package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyKeepsBothWithoutReplacing(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "archive.tar.gz")
	occupied := filepath.Join(dir, "archive.tar_1.gz")
	for path, contents := range map[string]string{source: "source", occupied: "occupied"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		path string
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			path, err := copyEntry(t.Context(), source, source, true)
			results <- result{path, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("concurrent copies: %+v %+v", first, second)
	}
	if first.path == second.path {
		t.Fatal("both copies reported the same destination")
	}
	for path, want := range map[string]string{
		source: "source", occupied: "occupied",
		filepath.Join(dir, "archive.tar_2.gz"): "source",
		filepath.Join(dir, "archive.tar_3.gz"): "source",
	} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q (%v), want %q", path, data, err, want)
		}
	}
	if err := renameExclusive(first.path, occupied); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing target was not rejected: %v", err)
	}
	folder := filepath.Join(dir, "project.v1")
	if err := os.Mkdir(folder, 0755); err != nil {
		t.Fatal(err)
	}
	name, err := copyEntry(t.Context(), folder, folder, true)
	if err != nil || name != filepath.Join(dir, "project.v1_1") {
		t.Fatalf("folder copy name %q: %v", name, err)
	}
}
