package server_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"probex/internal/files"
	"probex/internal/protocol"

	"github.com/coder/websocket/wsjson"
)

func TestWebLanguageFollowsEachConnection(t *testing.T) {
	f := newFixture(t, false)
	f.startAgent()
	node := f.node().ID
	en := newFileBrowser(t, f, node)
	zh := newFileBrowser(t, f, node)
	if err := wsjson.Write(t.Context(), zh.conn, map[string]string{"type": "language", "language": "zh"}); err != nil {
		t.Fatal(err)
	}
	assertNodeError := func(owner *ownerConnection, want string) {
		t.Helper()
		var result map[string]string
		owner.rpc(t, "nodes.add", "", "", map[string]string{"name": "test-node"}, 409, &result)
		if result["code"] != "name_exists" || result["error"] != want {
			t.Fatalf("management error = %v, want %q", result, want)
		}
	}
	assertNodeError(en.ownerConnection, "This node name is already in use.")
	assertNodeError(zh.ownerConnection, "该节点名称已被使用。")

	missing := filepath.Join(t.TempDir(), "missing.txt")
	for _, page := range []*fileBrowser{en, zh} {
		file := page.open(t, files.Request{Op: "text.read", Path: missing})
		var event fileStreamEvent
		err := wsjson.Read(t.Context(), file, &event)
		file.CloseNow()
		if err != nil || event.Code != "not_found" || event.Status != 404 {
			t.Fatalf("file error: %+v (%v)", event, err)
		}
		req := files.Request{Op: "batch", Action: "copy"}
		item, err := json.Marshal(files.BatchItem{Path: missing, Destination: missing + ".copy"})
		if err != nil {
			t.Fatal(err)
		}
		_, body, _ := page.exchange(t, req, string(item)+"\n", 200)
		var row files.BatchResult
		if err := json.Unmarshal([]byte(body), &row); err != nil || row.Failure == nil || row.Failure.Code != "not_found" {
			t.Fatalf("batch error: %s (%v)", body, err)
		}
		if page == zh {
			if want := "找不到所请求的资源。"; event.Error != want || row.Failure.Message != want {
				t.Fatalf("Chinese file errors = %q, %q", event.Error, row.Failure.Message)
			}
		} else if event.Error != "The requested item was not found." || row.Failure.Message != "The requested item was not found." {
			t.Fatalf("English file errors = %q, %q", event.Error, row.Failure.Message)
		}
	}
	if err := wsjson.Write(t.Context(), zh.conn, map[string]string{"type": "language", "language": "en"}); err != nil {
		t.Fatal(err)
	}
	assertNodeError(zh.ownerConnection, "This node name is already in use.")
	native, err := protocol.DialNative(t.Context(), f.http.NativeURL, nil, protocol.NativeHello{Purpose: "admin", Key: f.admin})
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	session := protocol.NewNativeSession(native)
	var welcome protocol.Message
	if err := session.ReadJSON(t.Context(), &welcome); err != nil || welcome.Type != "welcome" {
		t.Fatalf("native login: %+v (%v)", welcome, err)
	}
	if err := session.WriteJSON(t.Context(), map[string]any{
		"id": "duplicate", "method": "nodes.add", "params": map[string]string{"name": "test-node"},
	}); err != nil {
		t.Fatal(err)
	}
	var reply ownerFrame
	if err := session.ReadJSON(t.Context(), &reply); err != nil || reply.Error == nil || reply.Error.Message != "node name already exists" {
		t.Fatalf("native error: %+v (%v)", reply.Error, err)
	}
}

func TestHTTPWebLanguage(t *testing.T) {
	f := newFixture(t, false)
	for _, tc := range []struct{ query, accept, lang, message string }{
		{"", "zh-CN,en;q=0.8", "zh", "密码不正确"},
		{"", "en-US,zh;q=0.8", "en", "invalid password"},
		{"?lang=zh", "en", "zh", "密码不正确"},
	} {
		req, err := http.NewRequestWithContext(t.Context(), "POST", f.http.URL+"/api/login"+tc.query, strings.NewReader(`{"password":"bad"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept-Language", tc.accept)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var problem map[string]string
		err = json.NewDecoder(resp.Body).Decode(&problem)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 401 || resp.Header.Get("Content-Language") != tc.lang || problem["error"] != tc.message {
			t.Fatalf("%+v: HTTP %d, language %q, body %v (%v)", tc, resp.StatusCode, resp.Header.Get("Content-Language"), problem, err)
		}
	}
}
