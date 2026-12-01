package files

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestServiceWindowsSystemDriveListing(t *testing.T) {
	s := newService(t)
	root := os.Getenv("SystemDrive") + `\`
	path, rows := testDirectory(t, s, Request{Op: "list", Path: root})
	if !strings.EqualFold(path, root) || len(rows) == 0 {
		t.Fatalf("system drive %s returned %d rows", path, len(rows))
	}
}

func TestServiceWindowsCachedHiddenAttributes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hidden.txt")
	if err := os.WriteFile(path, []byte("cached"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	info, err := entries[0].Info()
	if err != nil || !hidden(info) {
		t.Fatalf("cached entry attributes unavailable: %v", err)
	}
}

func TestServiceWindowsDrivesPathsAndMetadata(t *testing.T) {
	s := newService(t)
	_, rows := testDirectory(t, s, Request{Op: "list"})
	if len(rows) == 0 {
		t.Fatal("no drives")
	}
	for _, e := range rows {
		if !filepath.IsAbs(e.Path) || e.Type != "directory" {
			t.Fatal(e)
		}
	}
	dir := filepath.Join(t.TempDir(), "中文 folder")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(dir, "hidden.txt")
	if err := os.WriteFile(hidden, []byte("hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(hidden)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	_, rows = testDirectory(t, s, Request{Op: "list", Path: dir})
	if len(rows) != 2 {
		t.Fatalf("expected hidden file and visible subdirectory: %+v", rows)
	}
	byName := map[string]Entry{}
	for _, e := range rows {
		byName[e.Name] = e
		if e.UID != nil || e.Owner != nil || e.Mode != nil {
			t.Fatal("invented POSIX metadata", e)
		}
	}
	if file, dir := byName["hidden.txt"], byName["sub"]; file.Type != "file" || !file.Hidden || dir.Type != "directory" || dir.Hidden {
		t.Fatalf("incorrect Windows attributes: %+v", rows)
	}
	var u Upload
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Directory: dir, Relative: "sub\\file.txt", Size: 3}, nil, 201, &u)
	endpoint := "/uploads/" + u.ID
	serviceRequest(t, s, "PATCH", endpoint, "owner", []byte("win"), http.Header{"Upload-Offset": []string{"0"}}, 200, &u)
	serviceRequest(t, s, "POST", endpoint+"/commit", "owner", nil, nil, 200, &u)
	response := serviceRequest(t, s, "GET", "/file?path="+url.QueryEscape(u.Path), "owner", nil, nil, 200, nil)
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(data) != "win" || !strings.HasPrefix(u.Path, filepath.VolumeName(dir)) {
		t.Fatal(u, string(data), err)
	}
	for _, relative := range []string{"..\\outside", "C:\\outside", "C:relative"} {
		serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Directory: dir, Relative: relative, Size: 1}, nil, 400, nil).Body.Close()
	}
}
