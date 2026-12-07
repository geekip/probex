package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"probex/internal/protocol"
)

func TestTOTPReferenceCodesAndLimits(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, vector := range []struct {
		unix int64
		code string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1234567890, "005924"},
		{20000000000, "353130"},
	} {
		if got := totpCode(secret, vector.unix/totpPeriod); got != vector.code {
			t.Errorf("TOTP at %d = %s, want %s", vector.unix, got, vector.code)
		}
	}
	now := time.Unix(1234567890, 0)
	var s Server
	factor := totpConfig{Secret: totpEncoding.EncodeToString(secret)}
	step, err := s.verifyCode(factor, totpCode(secret, now.Unix()/totpPeriod-1), now)
	if err != nil {
		t.Fatal("previous time step rejected", err)
	}
	factor.LastStep = step
	for i := 0; i < verificationLimit; i++ {
		if _, err := s.verifyCode(factor, totpCode(secret, step), now); classifyError(err).Code != "invalid_2fa_code" {
			t.Fatal("replayed OTP was accepted", err)
		}
	}
	if _, err := s.verifyCode(factor, totpCode(secret, step+1), now); classifyError(err).Status != 429 {
		t.Fatal("verification limits were not enforced", err)
	}
	now = now.Add(time.Minute)
	if _, err := s.verifyCode(factor, totpCode(secret, now.Unix()/totpPeriod), now); err != nil {
		t.Fatal("failed to verify after cooldown", err)
	}
}

func TestSecurityCredentialLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"security":{"password":"original-password"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s, err := New(store, Config{Password: "original-password", settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/login", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	signIn := func(password string) (string, *http.Cookie, error) {
		return s.authenticateBrowser(r, loginRequest{Password: password})
	}
	_, current, err := signIn("original-password")
	if err != nil || current == nil {
		t.Fatal("initial login failed", err)
	}
	_, other, err := signIn("original-password")
	if err != nil || other == nil {
		t.Fatal("second initial login failed", err)
	}
	owner := &fileOwner{ctx: t.Context(), session: current.Value, remote: r.RemoteAddr, host: r.Host, protected: true}
	otherOwner := &fileOwner{ctx: t.Context(), session: other.Value, remote: r.RemoteAddr, host: r.Host, protected: true}
	call := func(owner *fileOwner, method string, input map[string]string) (any, error) {
		params, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return s.securityOperation(owner, rpcRequest{Method: method, Params: params})
	}

	binding, err := call(owner, "security.2fa.setup", nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := binding.(map[string]string)
	uri, err := url.Parse(keys["uri"])
	if err != nil || uri.Scheme != "otpauth" || uri.Query().Get("secret") != keys["key"] {
		t.Fatal("invalid authenticator provisioning URI", err)
	}
	secret, err := totpEncoding.DecodeString(keys["key"])
	if err != nil || len(secret) != 20 {
		t.Fatal("invalid TOTP seed", err)
	}
	step := time.Now().Unix() / totpPeriod
	proof := map[string]string{"currentPassword": "original-password", "code": totpCode(secret, step-1)}
	if _, err := call(otherOwner, "security.2fa.enable", proof); err == nil {
		t.Fatal("binding could be confirmed from another session")
	}
	if _, err := call(owner, "security.2fa.enable", proof); err != nil {
		t.Fatal(err)
	}
	if s.browserSessionActive(other.Value) || !s.browserSessionActive(current.Value) {
		t.Fatal("enable did not revoke the other browser session")
	}

	challenge, cookie, err := signIn("original-password")
	if err != nil || challenge == "" || cookie != nil {
		t.Fatal("password step did not return a challenge without a cookie", err)
	}
	if _, _, err := s.authenticateBrowser(r, loginRequest{Challenge: challenge, Code: proof["code"]}); err == nil {
		t.Fatal("setup code could be reused for login")
	}
	code := totpCode(secret, step)
	if _, cookie, err := s.authenticateBrowser(r, loginRequest{Challenge: challenge, Code: code}); err != nil || cookie == nil {
		t.Fatal("verification did not issue a session", err)
	}
	if _, _, err := s.authenticateBrowser(r, loginRequest{Challenge: challenge, Code: code}); err == nil {
		t.Fatal("completed login challenge was reused")
	}
	persisted, err := readConfig(path)
	if err != nil || persisted.Security.totpConfig.LastStep != step {
		t.Fatal("login time step was not persisted", err)
	}

	if _, err := call(owner, "security.2fa.disable", map[string]string{"currentPassword": "bad", "code": totpCode(secret, step+1)}); err == nil {
		t.Fatal("two-step verification was disabled without the current password")
	}
	if _, err := call(owner, "security.2fa.disable", map[string]string{"currentPassword": "original-password", "code": totpCode(secret, step+1)}); err != nil {
		t.Fatal(err)
	}

	local, remote := net.Pipe()
	defer remote.Close()
	defer local.Close()
	native := protocol.NewNativeSession(local)
	if !s.trackNativeAdmin(native, "original-password") {
		t.Fatal("original password failed to open a native management connection")
	}
	if err := remote.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := call(owner, "security.password.update", map[string]string{"currentPassword": "original-password", "newPassword": "rotated-password"}); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Read(make([]byte, 1)); err == nil {
		t.Fatal("native connection survived password rotation")
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("native connection did not close")
	}
	if _, _, err := signIn("original-password"); err == nil {
		t.Fatal("old password still works")
	}
	if challenge, cookie, err := signIn("rotated-password"); err != nil || cookie == nil || challenge != "" {
		t.Fatal("password-only sign-in after disabling 2FA failed", err)
	}
	persisted, err = readConfig(path)
	if err != nil || persisted.Security.Password != "rotated-password" || persisted.Security.totpConfig != (totpConfig{}) {
		t.Fatal("credential updates were not persisted", err)
	}
}

func TestProtectedAuthRequest(t *testing.T) {
	s := Server{config: Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.42/32")}}}
	for i, tc := range []struct {
		url, peer, forwarded string
		protected            bool
	}{
		{"http://127.0.0.1:17892", "127.0.0.1:1234", "", true},
		{"http://example.test", "127.0.0.1:1234", "", false},
		{"http://example.test", "127.0.0.1:1234", "https", true},
		{"http://example.test", "192.0.2.1:1234", "https", false},
		{"http://example.test", "192.0.2.42:1234", "https", true},
		{"http://example.test", "192.0.2.42:1234", "", false},
		{"https://example.test", "192.0.2.1:1234", "", true},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("X-Forwarded-Proto", tc.forwarded)
			if got := s.protectedAuthRequest(req); got != tc.protected {
				t.Fatalf("protectedAuthRequest = %v, want %v", got, tc.protected)
			}
		})
	}
}
