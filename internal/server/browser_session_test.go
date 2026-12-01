package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBrowserSessionExpiryAndTabRevocation(t *testing.T) {
	for _, reason := range []string{"expires", "logout"} {
		t.Run(reason, func(t *testing.T) {
			store, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			app, err := New(store, Config{Password: "test"})
			if err != nil {
				t.Fatal(err)
			}
			endpoint := httptest.NewServer(app.Handler())
			defer endpoint.Close()
			defer app.Close()
			session := "test-page-session"
			expiry := time.Now().Add(time.Minute)
			if reason == "expires" {
				expiry = time.Now().Add(time.Second)
			}
			app.mu.Lock()
			app.sessions[session] = expiry
			app.mu.Unlock()
			headers := http.Header{"Origin": {endpoint.URL}, "Cookie": {"probex_session_http=" + session}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			open := func(path string) *websocket.Conn {
				t.Helper()
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(endpoint.URL, "http")+path, &websocket.DialOptions{HTTPHeader: headers})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.CloseNow() })
				return c
			}
			var sockets []*websocket.Conn
			for range 2 {
				tab := open("/ws/manage")
				var grant fileEvent
				if err := wsjson.Read(ctx, tab, &grant); err != nil || grant.Type != "session" {
					t.Fatal(grant, err)
				}
				sockets = append(sockets, tab, open("/ws/files?file_session="+grant.ID))
			}
			if reason == "logout" {
				req, err := http.NewRequestWithContext(ctx, "POST", endpoint.URL+"/api/logout", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header = headers
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatal(resp.Status)
				}
			}
			for _, c := range sockets {
				if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
					t.Fatalf("socket survived %s: %v", reason, err)
				}
			}
			tab := open("/ws/manage")
			var notice fileEvent
			if err := wsjson.Read(ctx, tab, &notice); err != nil || notice.Type != "unauthenticated" {
				t.Fatal(notice, err)
			}
		})
	}
}

func TestBrowserRoutesAndLoginLimits(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app, err := New(store, Config{Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.Handler()
	for _, path := range []string{"/agent", "/agent/data", "/registration", "/api/nodes", "/api/session", "/api/forwards", "/api/nodes/0/files", "/api/nodes/0/terminal", "/api/nodes/0/commands", "/api/file-sessions", "/api/uploads/1", "/api/nodes/0/text"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Errorf("retired %s returned %d", path, w.Code)
		}
	}
	for _, path := range []string{"/ws/terminal/0", "/ws/files", "/api/downloads/id", "/api/nodes/0/preview"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("browser session required by %s, got %d", path, w.Code)
		}
	}
	for i := 0; i < 11; i++ {
		r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"incorrect"}`))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if (i < 10 && w.Code != 401) || (i == 10 && w.Code != 429) {
			t.Fatalf("login attempt %d: %d", i+1, w.Code)
		}
	}
}
