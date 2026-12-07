package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"
)

func TestLoopbackProxyMatchesExactInterfaceIP(t *testing.T) {
	var app Server
	local := map[netip.Addr]struct{}{netip.MustParseAddr("192.0.2.42"): {}}
	ctx := context.WithValue(t.Context(), localProxyAddressesKey{}, local)
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://probex.test/api/session", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	for peer, want := range map[string]bool{"192.0.2.42:1234": true, "[::ffff:192.0.2.42]:1234": true, "192.0.2.43:1234": false} {
		req.RemoteAddr = peer
		if got := app.secureRequest(req); got != want {
			t.Errorf("HTTPS from %s = %t, want %t", peer, got, want)
		}
	}
}

func TestAmbiguousForwardedProto(t *testing.T) {
	var app Server
	req := httptest.NewRequest(http.MethodGet, "http://probex.test/api/session", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	for _, values := range [][]string{{"https", "http"}, {"https, http"}} {
		req.Header["X-Forwarded-Proto"] = values
		if app.secureRequest(req) {
			t.Errorf("conflicting protocol headers recognized as HTTPS: %v", values)
		}
	}
}

func TestSessionCookieTransportAndLogout(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app, err := New(store, Config{
		Password:       "test-admin",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.16/28"), netip.MustParsePrefix("2001:db8::1/128")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, test := range []struct {
		name, remote, forwarded string
		tls, secure             bool
	}{
		{"direct HTTP", "192.0.2.1:1234", "", false, false},
		{"direct HTTPS", "192.0.2.1:1234", "", true, true},
		{"local HTTPS proxy", "127.0.0.1:1234", "https", false, true},
		{"configured proxy CIDR", "192.0.2.17:1234", "https", false, true},
		{"configured IPv4-mapped peer", "[::ffff:192.0.2.17]:1234", "https", false, true},
		{"configured IPv6 proxy", "[2001:db8::1]:1234", "https", false, true},
		{"configured proxy using HTTP", "192.0.2.17:1234", "http", false, false},
		{"untrusted forwarded header", "192.0.2.1:1234", "https", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, "http://probex.test"+path, bytes.NewBufferString(body))
				r.RemoteAddr = test.remote
				r.Header.Set("X-Forwarded-Proto", test.forwarded)
				origin := "http://probex.test"
				if test.secure {
					origin = "https://probex.test"
				}
				r.Header.Set("Origin", origin)
				if test.tls {
					r.TLS = &tls.ConnectionState{}
				}
				if cookie != nil {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				app.Handler().ServeHTTP(w, r)
				return w
			}
			login := request("POST", "/api/login", `{"password":"test-admin"}`, nil)
			if login.Code != 200 {
				t.Fatal(login.Code, login.Body.String())
			}
			cookies := login.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatal("missing session cookie", cookies)
			}
			cookie := cookies[0]
			wantName, otherName := "probex_session_http", "probex_session"
			if test.secure {
				wantName, otherName = otherName, wantName
			}
			if cookie.Name != wantName || cookie.Secure != test.secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.MaxAge != 43200 {
				t.Fatal("incorrect cookie attributes", cookie)
			}
			if got := request("GET", "/api/downloads/test", "", cookie); got.Code != 410 {
				t.Fatal("valid session rejected", got.Code, got.Body.String())
			}
			if got := request("GET", "/api/downloads/test", "", &http.Cookie{Name: otherName, Value: cookie.Value}); got.Code != 401 {
				t.Fatal("cookie for other transport accepted", got.Code)
			}
			logout := request("POST", "/api/logout", "", cookie)
			if logout.Code != 200 {
				t.Fatal("logout failed", logout.Code)
			}
			removed := logout.Result().Cookies()
			if len(removed) != 1 || removed[0].Name != cookie.Name || removed[0].MaxAge != -1 || removed[0].Secure != cookie.Secure {
				t.Fatal("logout did not remove the matching cookie", removed)
			}
			if got := request("GET", "/api/downloads/test", "", cookie); got.Code != 401 {
				t.Fatal("logout did not revoke session", got.Code)
			}
		})
	}
}
