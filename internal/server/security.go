package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"probex/internal/protocol"
)

const (
	totpPeriod        = 30
	loginChallengeTTL = 2 * time.Minute
	setupTTL          = 5 * time.Minute
	verificationLimit = 5
)

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

type totpConfig struct {
	Secret   string `json:"secret"`
	LastStep int64  `json:"lastStep"`
}

func (factor totpConfig) valid() bool {
	secret, err := totpEncoding.DecodeString(factor.Secret)
	return err == nil && len(secret) == 20 && factor.LastStep >= 0
}

func totpCode(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(digest[offset:])&0x7fffffff)%1_000_000)
}

type pendingSetup struct {
	session string
	secret  string
	expires time.Time
}

type authentication struct {
	// Serializes credential changes, verification, and new session issuance.
	// The settings store releases its own lock before browser sessions are touched.
	mu         sync.Mutex
	challenges map[string]time.Time
	setup      pendingSetup
	failures   loginFailures
	native     map[*protocol.NativeSession]struct{}
}

type securityStatus struct {
	TwoFactor       bool `json:"twoFactor"`
	Protected       bool `json:"protected"`
	PasswordManaged bool `json:"passwordManaged"`
}

func protectedAuthRequest(r *http.Request) bool {
	if secureRequest(r) {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback() && localManagement("http://"+r.Host)
}

func (s *Server) activePassword(stored string) string {
	if s.config.passwordOverride {
		return s.config.Password
	}
	return stored
}

func (s *Server) trackNativeAdmin(conn *protocol.NativeSession, password string) bool {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	stored, _ := s.settings.credentials()
	if !equal(password, s.activePassword(stored)) {
		return false
	}
	s.auth.native[conn] = struct{}{}
	return true
}

func (s *Server) untrackNativeAdmin(conn *protocol.NativeSession) {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	delete(s.auth.native, conn)
}

func (s *Server) verifyCode(factor totpConfig, code string, now time.Time) (int64, error) {
	if !s.auth.failures.until.After(now) {
		s.auth.failures = loginFailures{}
	}
	if s.auth.failures.count >= verificationLimit {
		return 0, operationError(429, "verification_limited", "too many verification attempts")
	}
	secret, err := totpEncoding.DecodeString(factor.Secret)
	if err != nil {
		return 0, err
	}
	current := now.Unix() / totpPeriod
	if len(code) == 6 {
		for _, step := range []int64{current - 1, current, current + 1} {
			if subtle.ConstantTimeCompare([]byte(code), []byte(totpCode(secret, step))) == 1 {
				if step > factor.LastStep {
					s.auth.failures = loginFailures{}
					return step, nil
				}
				break
			}
		}
	}
	if s.auth.failures.count == 0 {
		s.auth.failures.until = now.Add(time.Minute)
	}
	s.auth.failures.count++
	return 0, operationError(400, "invalid_2fa_code", "invalid or already used verification code")
}

type loginRequest struct {
	Password  string `json:"password"`
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" && !sameOrigin(r) {
		problem(w, r, 403, "origin rejected")
		return
	}
	var body loginRequest
	if !decode(w, r, &body) {
		return
	}
	challenge, cookie, err := s.authenticateBrowser(r, body)
	if err != nil {
		failure := classifyError(err)
		writeWebProblem(w, r, failure.Status, failure.Code, failure.Message)
		return
	}
	if challenge != "" {
		writeJSON(w, 200, map[string]string{"challenge": challenge})
		return
	}
	http.SetCookie(w, cookie)
	writeJSON(w, 200, map[string]bool{"authenticated": true})
}

func (s *Server) authenticateBrowser(r *http.Request, body loginRequest) (string, *http.Cookie, error) {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	password, factor := s.settings.credentials()
	now := time.Now()
	if factor.Secret != "" && !protectedAuthRequest(r) {
		return "", nil, operationError(403, "security_transport", "security settings and two-step login require HTTPS or localhost")
	}
	if body.Challenge != "" {
		if factor.Secret == "" || !s.auth.challenges[body.Challenge].After(now) {
			delete(s.auth.challenges, body.Challenge)
			return "", nil, operationError(400, "login_challenge_expired", "login challenge expired")
		}
		step, err := s.verifyCode(factor, body.Code, now)
		if err != nil {
			return "", nil, err
		}
		factor.LastStep = step
		if err := s.settings.saveCredentials(password, factor); err != nil {
			return "", nil, err
		}
		delete(s.auth.challenges, body.Challenge)
	} else {
		status := s.acceptLogin(r.RemoteAddr, equal(body.Password, s.activePassword(password)))
		switch status {
		case http.StatusTooManyRequests:
			return "", nil, operationError(status, "", "too many login attempts")
		case http.StatusUnauthorized:
			return "", nil, operationError(status, "", "invalid password")
		}
		if factor.Secret != "" {
			for id, expiry := range s.auth.challenges {
				if !expiry.After(now) {
					delete(s.auth.challenges, id)
				}
			}
			if len(s.auth.challenges) >= 64 {
				return "", nil, operationError(429, "verification_limited", "too many verification attempts")
			}
			challenge := protocol.RandomID()
			s.auth.challenges[challenge] = now.Add(loginChallengeTTL)
			s.revokeSession(s.sessionID(r))
			return challenge, nil, nil
		}
	}
	return "", s.newBrowserSession(r, now), nil
}

func (s *Server) securityOperation(owner *fileOwner, req rpcRequest) (any, error) {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	if owner.ctx.Err() != nil || !s.browserSessionActive(owner.session) {
		return nil, operationError(401, "unauthorized", "login required")
	}
	password, factor := s.settings.credentials()
	status := securityStatus{
		TwoFactor:       factor.Secret != "",
		Protected:       owner.protected,
		PasswordManaged: !s.config.passwordOverride,
	}
	if req.Method == "security.get" {
		return status, nil
	}
	if !owner.protected {
		return nil, operationError(403, "security_transport", "security settings and two-step login require HTTPS or localhost")
	}
	now := time.Now()
	switch req.Method {
	case "security.2fa.setup":
		if status.TwoFactor {
			return nil, operationError(409, "two_factor_enabled", "two-step verification is already enabled")
		}
		var secret [20]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return nil, err
		}
		encoded := totpEncoding.EncodeToString(secret[:])
		s.auth.setup = pendingSetup{session: owner.session, secret: encoded, expires: now.Add(setupTTL)}
		uri := url.URL{
			Scheme: "otpauth", Host: "totp", Path: "/Probex:" + owner.host,
			RawQuery: url.Values{"secret": {encoded}, "issuer": {"Probex"}}.Encode(),
		}
		return map[string]string{"key": encoded, "uri": uri.String()}, nil
	case "security.password.update", "security.2fa.enable", "security.2fa.disable":
		var input struct {
			CurrentPassword string `json:"currentPassword"`
			NewPassword     string `json:"newPassword"`
			Code            string `json:"code"`
		}
		if err := req.decode(&input); err != nil {
			return nil, err
		}
		changePassword := req.Method == "security.password.update"
		if changePassword && !status.PasswordManaged {
			return nil, operationError(409, "password_external", "the management password is supplied at startup")
		}
		switch s.acceptLogin(owner.remote, equal(input.CurrentPassword, s.activePassword(password))) {
		case http.StatusTooManyRequests:
			return nil, operationError(429, "", "too many login attempts")
		case http.StatusUnauthorized:
			return nil, operationError(400, "invalid_current_password", "invalid current password")
		}
		switch req.Method {
		case "security.password.update":
			if strings.TrimSpace(input.NewPassword) == "" {
				return nil, operationError(400, "new_password_required", "new password required")
			}
			if equal(input.NewPassword, password) {
				return status, nil
			}
			password = input.NewPassword
		case "security.2fa.enable":
			if status.TwoFactor {
				return nil, operationError(409, "two_factor_enabled", "two-step verification is already enabled")
			}
			setup := s.auth.setup
			if setup.session != owner.session || !setup.expires.After(now) {
				return nil, operationError(400, "setup_expired", "verification setup expired")
			}
			factor = totpConfig{Secret: setup.secret}
			step, err := s.verifyCode(factor, input.Code, now)
			if err != nil {
				return nil, err
			}
			factor.LastStep = step
		case "security.2fa.disable":
			if !status.TwoFactor {
				return nil, operationError(409, "two_factor_disabled", "two-step verification is already disabled")
			}
			if _, err := s.verifyCode(factor, input.Code, now); err != nil {
				return nil, err
			}
			factor = totpConfig{}
		}
		if err := s.settings.saveCredentials(password, factor); err != nil {
			return nil, err
		}
		s.auth.setup = pendingSetup{}
		s.auth.failures = loginFailures{}
		clear(s.auth.challenges)
		s.revokeOtherBrowserSessions(owner.session)
		if changePassword {
			for conn := range s.auth.native {
				conn.Close()
			}
		}
		status.TwoFactor = factor.Secret != ""
		return status, nil
	default:
		return nil, operationError(404, "not_found", "not found")
	}
}
