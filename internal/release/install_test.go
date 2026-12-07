//go:build unix

package release

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func oldExecutable(t *testing.T) *executable {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probex")
	if err := os.WriteFile(path, []byte("old executable"), 0555); err != nil {
		t.Fatal(err)
	}
	e, err := openExecutable(path)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func requireFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: got %q, %v; want %q", path, got, err, want)
	}
}

func TestInstallAndRestoreSharedExecutable(t *testing.T) {
	e := oldExecutable(t)
	other, err := openExecutable(e.path)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo probex 1.1.0\n")
	o := signedOffer(t, data)

	lock, err := other.lock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	unrelated := filepath.Join(filepath.Dir(e.path), "unrelated")
	if err := os.WriteFile(unrelated, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unrelated, e.sibling(".new")); err != nil {
		t.Fatal(err)
	}
	installed := make(chan error, 1)
	go func() { installed <- e.install(o, "agent", "1.0.0", o.Target, data) }()
	select {
	case err := <-installed:
		t.Fatalf("install returned before the other process unlocked: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	requireFile(t, e.path, []byte("old executable"))
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	requireFile(t, e.path, data)
	requireFile(t, unrelated, []byte("untouched"))
	requireFile(t, e.sibling(".old"), []byte("old executable"))
	info, err := os.Stat(e.path)
	if err != nil || info.Mode().Perm() != e.original.Mode().Perm() {
		t.Fatalf("mode preservation: %v, %v", info, err)
	}
	if err := other.install(o, "agent", "1.0.0", o.Target, data); err != nil || other.installed != nil {
		t.Fatalf("second instance: installed=%v, err=%v", other.installed, err)
	}
	requireFile(t, e.sibling(".old"), []byte("old executable"))
	if err := e.rollbackLocked(); err != nil {
		t.Fatal(err)
	}
	requireFile(t, e.path, []byte("old executable"))
}

func TestFailedInstallPreservesOriginal(t *testing.T) {
	e := oldExecutable(t)
	data := []byte("signed but not executable")
	o := signedOffer(t, data)
	for _, input := range [][]byte{[]byte("tampered"), data} {
		if err := e.install(o, "agent", "1.0.0", o.Target, input); err == nil {
			t.Fatalf("installed %q", input)
		}
		requireFile(t, e.path, []byte("old executable"))
		if _, err := os.Stat(e.sibling(".old")); !os.IsNotExist(err) {
			t.Fatalf("unexpected backup after failure: %v", err)
		}
	}
	e = oldExecutable(t)
	older := []byte("#!/bin/sh\necho probex 1.0.0\n")
	o = signedOffer(t, older)
	if err := e.install(o, "agent", "1.0.0", o.Target, older); err == nil {
		t.Fatal("installed signed binary reporting the wrong version")
	}
	requireFile(t, e.path, []byte("old executable"))
}
