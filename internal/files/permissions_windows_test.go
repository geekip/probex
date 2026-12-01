package files

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNativePermissionsWindows(t *testing.T) {
	s := newService(t)
	path := filepath.Join(t.TempDir(), "test.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	get := func() permissions {
		t.Helper()
		var data bytes.Buffer
		r, _ := serveNativeTest(t, s, Request{Op: "permissions.get", Path: path}, nil, &data)
		var p permissions
		if r.Failure != nil {
			t.Fatal(r.Failure)
		}
		if err := json.Unmarshal(data.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	before := get()
	if before.Editable || before.Mode != nil || before.User.ID == "" || len(before.Rules) == 0 {
		t.Fatalf("expected a read-only native ACL, got %+v", before)
	}
	mode := uint16(07777)
	r, _ := serveNativeTest(t, s, Request{Op: "permissions.set", Path: path, Permissions: &PermissionEdit{Mode: &mode}}, nil, io.Discard)
	if r.Failure == nil || r.Failure.Code != "unsupported" || r.Path != "" {
		t.Fatal(r)
	}
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(get())
	if !bytes.Equal(b, a) {
		t.Fatalf("ACL changed: %s -> %s", b, a)
	}
}
