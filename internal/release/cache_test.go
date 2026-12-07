package release

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"probex/internal/filelock"
)

func isolateReleaseCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
	return dir
}

func testCacheOffer(data string) Offer {
	return Offer{Product: "agent", Target: "linux-amd64", Version: "1.0.0", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
}

func TestReleaseCacheSharedAcrossProcesses(t *testing.T) {
	const body = "same binary across process restarts"
	if uri := os.Getenv("PROBEX_TEST_RELEASE_CACHE_SERVER"); uri != "" {
		s, err := NewSource("url", uri, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		data, err := s.Download(t.Context(), "artifact", testCacheOffer(body))
		if err != nil || string(data) != body {
			t.Fatalf("child: %q %v", data, err)
		}
		return
	}
	isolateReleaseCache(t)
	entered, finish := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(entered)
		}
		<-finish
		io.WriteString(w, body)
	}))
	defer server.Close()
	start := func() <-chan error {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReleaseCacheSharedAcrossProcesses$")
		cmd.Env = append(os.Environ(), "PROBEX_TEST_RELEASE_CACHE_SERVER="+server.URL)
		done := make(chan error, 1)
		go func() {
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%w: %s", err, out)
			}
			done <- err
		}()
		return done
	}
	first := start()
	select {
	case <-entered:
	case <-time.After(6 * time.Second):
		close(finish)
		t.Fatal("first process did not start download")
	}
	second := start()
	close(finish)
	for _, done := range []<-chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-start(); err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("three processes fetched %d times", n)
	}
}

func TestReleaseCacheRecovery(t *testing.T) {
	isolateReleaseCache(t)
	body := "original verified release"
	expectedNew := "next verified release"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; io.WriteString(w, body) }))
	defer server.Close()
	s, err := NewSource("url", server.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	oldOffer := testCacheOffer(body)
	newOffer := testCacheOffer(expectedNew)
	newOffer.Version = "1.1.0"
	get := func(o Offer) string {
		t.Helper()
		d, err := s.Download(t.Context(), "binary", o)
		if err != nil {
			t.Fatal(err)
		}
		return string(d)
	}
	if data := get(oldOffer); data != body {
		t.Fatal(data)
	}
	slot, err := s.cachePath(oldOffer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Download(t.Context(), "binary", newOffer); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	if requests != 2 || get(oldOffer) != body || requests != 2 {
		t.Fatal("lost previous verified version", requests)
	}
	if _, err := os.Stat(slot + ".part"); !os.IsNotExist(err) {
		t.Fatal("unfinished stage", err)
	}
	body = expectedNew
	if get(newOffer) != body || requests != 3 {
		t.Fatal("new release not published", requests)
	}
	if err := os.WriteFile(slot, []byte("damaged cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(slot+".part", []byte("interrupted process"), 0600); err != nil {
		t.Fatal(err)
	}
	if get(newOffer) != body || requests != 4 {
		t.Fatal("cache was not repaired", requests)
	}
	if get(newOffer) != body || requests != 4 {
		t.Fatal("repaired cache was not reused", requests)
	}
	entries, err := os.ReadDir(filepath.Dir(slot))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected only slot/lock: %v %v", entries, err)
	}
}

func TestReleaseCacheWaitCancellation(t *testing.T) {
	isolateReleaseCache(t)
	o := testCacheOffer("agent")
	s, err := NewSource("url", "https://never-requested.test", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	slot, err := s.cachePath(o)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := filelock.Open(slot + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = s.Download(ctx, "binary", o)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("blocked caller did not return cancellation", err)
	}
}

func TestReleaseCacheRejectsSharedOrSymlinkedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode and symlink checks")
	}
	dir := isolateReleaseCache(t)
	id, err := cacheUserID()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "probex-releases-"+id)
	outside := t.TempDir()
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	s, _ := NewSource("url", "http://never-requested.test", nil, "")
	if _, err = s.cachePath(testCacheOffer("data")); err == nil {
		t.Fatal("accepted symlink cache root")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = s.cachePath(testCacheOffer("data")); err == nil {
		t.Fatal("accepted publicly accessible cache root")
	}
	if os.Geteuid() == 0 {
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, 65534, -1); err != nil {
			t.Skipf("user namespace restricts chown: %v", err)
		}
		if _, err = s.cachePath(testCacheOffer("data")); err == nil {
			t.Fatal("accepted cache root owned by a different UID")
		}
	}
}
