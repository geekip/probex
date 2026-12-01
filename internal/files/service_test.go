package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestServiceInitialUserDirectory(t *testing.T) {
	home := filepath.Join(t.TempDir(), "用户 home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	variable := "HOME"
	if runtime.GOOS == "windows" {
		variable = "USERPROFILE"
	}
	t.Setenv(variable, home)
	s := newService(t)
	path, _ := testDirectory(t, s, Request{Op: "list", Initial: true})
	if path != home {
		t.Fatalf("initial directory=%q, want %q", path, home)
	}
	explicit := t.TempDir()
	path, _ = testDirectory(t, s, Request{Op: "list", Initial: true, Path: explicit})
	if path != explicit {
		t.Fatalf("explicit directory=%q, want %q", path, explicit)
	}
}

func fixtureRequest(method, route, owner string, headers http.Header, body io.Reader, length int64) (Request, error) {
	q := Request{Owner: owner}
	target, err := url.ParseRequestURI("/" + strings.TrimPrefix(route, "/"))
	if err != nil {
		return q, failure("invalid_request", "invalid file route")
	}
	query := target.Query()
	q.Path = query.Get("path")
	resource := strings.TrimPrefix(target.Path, "/")
	switch {
	case resource == "uploads" && method == "POST":
		q.Op, q.Upload = "upload.begin", new(UploadRequest)
		return q, decodeArguments(body, q.Upload)
	case strings.HasPrefix(resource, "owners/") && method == "DELETE":
		q.Op = "owner.cancel"
		if owner == "" || owner != strings.TrimPrefix(resource, "owners/") {
			return q, failure("unauthorized", "file owner mismatch")
		}
	case strings.HasPrefix(resource, "uploads/"):
		var action string
		q.ID, action, _ = strings.Cut(strings.TrimPrefix(resource, "uploads/"), "/")
		switch {
		case method == "PATCH" && action == "":
			q.Op, q.Length = "upload.write", length
			q.Offset, err = strconv.ParseInt(headers.Get("Upload-Offset"), 10, 64)
			if err != nil {
				return q, failure("offset_conflict", "invalid upload offset")
			}
			if length < 0 || length > UploadChunk {
				return q, failure("invalid_request", "invalid upload chunk length")
			}
		case method == "HEAD" && action == "":
			q.Op = "upload.status"
		case method == "DELETE" && action == "":
			q.Op = "upload.cancel"
		case method == "POST" && action == "commit":
			q.Op = "upload.commit"
		}
	case method == "GET" && resource == "files":
		q.Op, q.Initial = "list", query.Get("initial") == "true"
	case method == "GET" && (resource == "stat" || resource == "resolve"):
		q.Op = resource
	case method == "GET" && resource == "file":
		q.Op = "read"
	case method == "HEAD" && resource == "file":
		q.Op = "read.info"
	case method == "DELETE" && resource == "file":
		q.Op, q.Recursive = "remove", query.Get("recursive") == "true"
	case method == "GET" && resource == "links":
		q.Op = "link.get"
	default:
		switch method + " " + resource {
		case "POST directories":
			q.Op = "mkdir"
		case "POST files":
			q.Op = "create"
		case "POST files/rename":
			q.Op = "rename"
		case "POST files/copy":
			q.Op = "copy"
		case "POST links":
			q.Op = "link.create"
		case "PUT links":
			q.Op = "link.edit"
		}
		if q.Op != "" {
			var args struct {
				Path        string `json:"path"`
				Destination string `json:"destination"`
				Target      string `json:"target"`
				Hard        bool   `json:"hard"`
			}
			if err := decodeArguments(body, &args); err != nil {
				return q, err
			}
			q.Path, q.Destination, q.Target, q.Hard = args.Path, args.Destination, args.Target, args.Hard
		}
	}
	if q.Op == "" {
		return q, failure("invalid_operation", "unsupported file operation")
	}
	return q, nil
}

func decodeArguments(body io.Reader, args any) error {
	if body == nil {
		return failure("invalid_request", "missing file arguments")
	}
	d := json.NewDecoder(io.LimitReader(body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(args); err != nil {
		return failure("invalid_request", err.Error())
	}
	return nil
}

func serviceRequest(t *testing.T, s *Service, method, path, owner string, body any, headers http.Header, want int, result any) *http.Response {
	t.Helper()
	var encoded []byte
	switch value := body.(type) {
	case []byte:
		encoded = value
	case nil:
	default:
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request, err := fixtureRequest(method, path, owner, headers, bytes.NewReader(encoded), int64(len(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	// The sparse-offset test sends its native read offset directly.
	if raw := headers.Get("Range"); raw != "" {
		request.Offset, err = strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(raw, "bytes="), "-"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
	}
	c, node := net.Pipe()
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		defer node.Close()
		done <- s.Serve(t.Context(), node)
	}()
	if err := protocol.WriteFrameJSON(c, request); err != nil {
		t.Fatal(err)
	}
	if request.Op == "upload.write" {
		if _, err := c.Write(encoded); err != nil {
			t.Fatal(err)
		}
	}
	var reply Reply
	if err := protocol.ReadFrameJSON(c, &reply); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	response := &http.Response{Header: http.Header{}, StatusCode: 200}
	switch request.Op {
	case "create", "mkdir", "copy", "link.create", "upload.begin":
		response.StatusCode = 201
	}
	if request.Op == "read" && request.Offset > 0 {
		response.StatusCode = 206
	}
	if reply.Failure != nil {
		response.StatusCode = reply.Failure.HTTPStatus()
		data, _ = json.Marshal(reply.Failure)
	} else if u := reply.Upload; u != nil {
		response.Header.Set("Upload-Offset", strconv.FormatInt(u.Offset, 10))
		data, _ = json.Marshal(u)
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	if response.StatusCode != want {
		b, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("%s %s got %d want %d: %s", method, path, response.StatusCode, want, b)
	}
	if result != nil {
		defer response.Body.Close()
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	return response
}
func newService(t *testing.T) *Service {
	t.Helper()
	s := New()
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}
func TestServiceAuthOwnerCancellationAndConflicts(t *testing.T) {
	s := newService(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(dest, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	serviceRequest(t, s, "DELETE", "/file?recursive=true", "owner", nil, nil, 400, nil).Body.Close()
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: dest, Size: 3}, nil, 409, nil).Body.Close()
	for _, relative := range []string{"../outside", "/absolute"} {
		serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Directory: dir, Relative: relative, Size: 3}, nil, 400, nil).Body.Close()
	}
	var u Upload
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: dest, Overwrite: true, Size: 3}, nil, 201, &u)
	path := "/uploads/" + u.ID
	serviceRequest(t, s, "HEAD", path, "other", nil, nil, 403, nil).Body.Close()
	serviceRequest(t, s, "PATCH", path, "owner", []byte("new"), http.Header{"Upload-Offset": []string{"1"}}, 409, nil).Body.Close()
	serviceRequest(t, s, "POST", path+"/commit", "owner", nil, nil, 409, nil).Body.Close()
	serviceRequest(t, s, "PATCH", path, "owner", []byte("new"), http.Header{"Upload-Offset": []string{"0"}}, 200, &u)
	serviceRequest(t, s, "DELETE", "/owners/owner", "owner", nil, nil, 200, nil).Body.Close()
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: dest, Overwrite: true, Size: 3}, nil, 410, nil).Body.Close()
	if b, err := os.ReadFile(dest); err != nil || string(b) != "original" {
		t.Fatal(string(b), err)
	}
	if temp, _ := filepath.Glob(filepath.Join(dir, ".probex-upload-*")); len(temp) != 0 {
		t.Fatal(temp)
	}
}
func TestService64BitOffsetsAndRange(t *testing.T) {
	s := newService(t)
	dest := filepath.Join(t.TempDir(), "sparse.bin")
	offset := int64(1<<33) + 123
	payload := []byte("high-offset-data")
	var u Upload
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: dest, Size: offset + int64(len(payload))}, nil, 201, &u)
	// Sparse local preparation avoids sending eight GiB while testing real 64-bit seeks.
	s.mu.Lock()
	active := s.uploads[u.ID]
	s.mu.Unlock()
	active.mu.Lock()
	if err := active.file.Truncate(offset); err != nil {
		t.Fatal(err)
	}
	if _, err := active.file.Seek(offset, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	active.Offset = offset
	active.mu.Unlock()
	path := "/uploads/" + u.ID
	serviceRequest(t, s, "PATCH", path, "owner", payload, http.Header{"Upload-Offset": []string{fmt.Sprint(offset)}}, 200, &u)
	response := serviceRequest(t, s, "HEAD", path, "owner", nil, nil, 200, nil)
	if response.Header.Get("Upload-Offset") != fmt.Sprint(offset+int64(len(payload))) {
		t.Fatal(response.Header)
	}
	response.Body.Close()
	serviceRequest(t, s, "POST", path+"/commit", "owner", nil, nil, 200, &u)
	response = serviceRequest(t, s, "GET", "/file?path="+url.QueryEscape(dest), "owner", nil, http.Header{"Range": []string{fmt.Sprintf("bytes=%d-", offset)}}, 206, nil)
	b, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !bytes.Equal(b, payload) {
		t.Fatal(b, err)
	}
	if info, err := os.Stat(dest); err != nil || info.Size() != offset+int64(len(payload)) {
		t.Fatal(info, err)
	}
}
func TestServiceCommitVersionAndPermissions(t *testing.T) {
	s := newService(t)
	dest := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(dest, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	version, err := FileHash(dest)
	if err != nil {
		t.Fatal(err)
	}
	var u Upload
	serviceRequest(t, s, "POST", "/uploads", "owner", UploadRequest{Path: dest, Size: 3, Overwrite: true, IfMatch: version}, nil, 201, &u)
	path := "/uploads/" + u.ID
	serviceRequest(t, s, "PATCH", path, "owner", []byte("new"), http.Header{"Upload-Offset": []string{"0"}}, 200, &u)
	if err := os.WriteFile(dest, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	serviceRequest(t, s, "POST", path+"/commit", "owner", nil, nil, 409, nil).Body.Close()
	b, err := os.ReadFile(dest)
	if err != nil || sha256.Sum256(b) != sha256.Sum256([]byte("external")) {
		t.Fatal(string(b), err)
	}
	serviceRequest(t, s, "DELETE", path, "owner", nil, nil, 200, nil).Body.Close()
}

func TestServiceDirectoryOperationsPreserveConflicts(t *testing.T) {
	s := newService(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "new-directory")
	serviceRequest(t, s, "POST", "/directories", "owner", map[string]string{"path": dir}, nil, 201, nil).Body.Close()
	serviceRequest(t, s, "POST", "/directories", "owner", map[string]string{"path": dir}, nil, 409, nil).Body.Close()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	for _, p := range []string{first, second} {
		serviceRequest(t, s, "POST", "/files", "owner", map[string]string{"path": p}, nil, 201, nil).Body.Close()
	}
	serviceRequest(t, s, "POST", "/files/rename", "owner", map[string]string{"path": first, "destination": second}, nil, 409, nil).Body.Close()
	if _, err := os.Stat(first); err != nil {
		t.Fatal("rename conflict removed source", err)
	}
	serviceRequest(t, s, "DELETE", "/file?path="+url.QueryEscape(dir), "owner", nil, nil, 409, nil).Body.Close()
	if _, err := os.Stat(first); err != nil {
		t.Fatal("non-recursive delete removed child", err)
	}
	serviceRequest(t, s, "DELETE", "/file?recursive=true&path="+url.QueryEscape(dir), "owner", nil, nil, 200, nil).Body.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("recursive delete did not remove directory", err)
	}
}
