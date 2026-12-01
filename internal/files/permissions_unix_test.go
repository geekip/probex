//go:build linux || darwin

package files

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNativePermissionsUnix(t *testing.T) {
	s := newService(t)
	root := t.TempDir()
	dir := filepath.Join(root, "tree")
	subdir := filepath.Join(dir, "nested")
	file := filepath.Join(subdir, "file.txt")
	outside := filepath.Join(root, "untouched.txt")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, outside} {
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	get := func(path string) permissions {
		t.Helper()
		var data bytes.Buffer
		reply, _ := serveNativeTest(t, s, Request{Op: "permissions.get", Path: path}, nil, &data)
		var p permissions
		if reply.Failure != nil {
			t.Fatal(reply.Failure)
		}
		if err := json.Unmarshal(data.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	update := func(path string, edit PermissionEdit, recursive bool) Reply {
		t.Helper()
		r, _ := serveNativeTest(t, s, Request{Op: "permissions.set", Path: path, Permissions: &edit, Recursive: recursive}, nil, io.Discard)
		return r
	}
	check := func(path string, want uint16) {
		t.Helper()
		p := get(path)
		if p.Mode == nil || *p.Mode != want {
			t.Fatalf("%s mode %v, expected %04o", path, p.Mode, want)
		}
	}

	initial := get(file)
	if initial.Mode == nil || *initial.Mode != 0600 || !initial.Editable ||
		initial.User.ID == "" || initial.Group.ID == "" || len(initial.Users) == 0 || len(initial.Groups) == 0 {
		t.Fatalf("invalid inspection: %+v", initial)
	}
	none := uint16(0)
	if r := update(file, PermissionEdit{Mode: &none}, false); r.Failure != nil || r.Path != file {
		t.Fatal(r)
	}
	check(file, 0)
	special := uint16(04750)
	if r := update(file, PermissionEdit{User: initial.User.ID, Group: initial.Group.ID, Mode: &special}, false); r.Failure != nil {
		t.Fatal(r.Failure)
	}
	check(file, special)
	var data bytes.Buffer
	r, _ := serveNativeTest(t, s, Request{Op: "stat", Path: file}, nil, &data)
	var entry Entry
	if err := json.Unmarshal(data.Bytes(), &entry); r.Failure != nil || err != nil ||
		entry.Mode == nil || *entry.Mode != "-rwsr-x---" {
		t.Fatalf("file list entry %s: %v, %v", data.String(), r.Failure, err)
	}

	treeMode := uint16(0751)
	if r := update(dir, PermissionEdit{Mode: &treeMode}, true); r.Failure != nil || r.Path != dir {
		t.Fatal(r)
	}
	for _, p := range []string{dir, subdir, file} {
		check(p, treeMode)
	}
	check(outside, 0600)
	if get(link).Editable {
		t.Fatal("symbolic link was editable")
	}
	if r := update(link, PermissionEdit{Mode: &treeMode}, false); r.Failure == nil || r.Failure.Code != "unsupported" || r.Path != "" {
		t.Fatal(r)
	}
	if r := update(file, PermissionEdit{Group: "probex-group-does-not-exist", Mode: &none}, false); r.Failure == nil || r.Path != "" {
		t.Fatal(r)
	}
	check(file, treeMode)
}
