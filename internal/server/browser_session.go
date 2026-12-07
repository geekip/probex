package server

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"probex/internal/protocol"
)

type loginFailures struct {
	until time.Time
	count int
}

func (s *Server) sessionID(r *http.Request) string {
	c, err := r.Cookie(s.sessionCookieName(r))
	if err != nil {
		return ""
	}
	if !s.browserSessionActive(c.Value) {
		return ""
	}
	return c.Value
}

func (s *Server) browserSessionActive(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id].After(time.Now())
}

func (s *Server) newBrowserSession(r *http.Request, now time.Time) *http.Cookie {
	s.revokeSession(s.sessionID(r))
	id := protocol.RandomID()
	duration := time.Duration(s.settings.current().Server.SessionHours) * time.Hour
	s.mu.Lock()
	for key, expiry := range s.sessions {
		if !expiry.After(now) {
			delete(s.sessions, key)
		}
	}
	s.sessions[id] = now.Add(duration)
	s.mu.Unlock()
	return &http.Cookie{Name: s.sessionCookieName(r), Value: id, Path: "/", HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteStrictMode, MaxAge: int(duration.Seconds())}
}

func (s *Server) revokeOtherBrowserSessions(keep string) {
	s.mu.Lock()
	var revoked []string
	for id := range s.sessions {
		if id != keep {
			delete(s.sessions, id)
			revoked = append(revoked, id)
		}
	}
	s.mu.Unlock()
	for _, id := range revoked {
		s.revokeSession(id)
	}
}

func (s *Server) revokeSession(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	delete(s.sessions, id)
	var sockets []*websocket.Conn
	for conn, sid := range s.terminals {
		if sid == id {
			sockets = append(sockets, conn)
		}
	}
	s.mu.Unlock()
	s.stopFileSessions(id)
	for _, conn := range sockets {
		conn.CloseNow()
	}
}

func (s *Server) browserOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		socket := r.Header.Get("Upgrade") != ""
		if (socket || r.Header.Get("Origin") != "" || r.Method != "GET" && r.Method != "HEAD") && !s.sameOrigin(r) {
			problem(w, r, 403, "origin rejected")
			return
		}
		id := s.sessionID(r)
		if id == "" {
			// Browser scripts cannot inspect the HTTP status on a failed WebSocket
			// upgrade. Report a missing session on the management connection.
			if socket && r.URL.Path == "/ws/manage" {
				c, err := websocket.Accept(w, r, nil)
				if err == nil {
					defer c.CloseNow()
					ctx, done := context.WithTimeout(r.Context(), 5*time.Second)
					defer done()
					wsjson.Write(ctx, c, map[string]string{"type": "unauthenticated"})
					c.Close(websocket.StatusPolicyViolation, "login required")
				}
			} else {
				problem(w, r, 401, "login required")
			}
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, id)))
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(sessionKey{}).(string)
	s.revokeSession(id)
	http.SetCookie(w, &http.Cookie{Name: s.sessionCookieName(r), Value: "", Path: "/", HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) acceptLogin(remote string, good bool) int {
	// The management server only trusts the socket peer for throttling.
	ip, _, err := net.SplitHostPort(remote)
	if err != nil {
		ip = remote
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for addr, entry := range s.loginAttempts {
		if !entry.until.After(now) {
			delete(s.loginAttempts, addr)
		}
	}
	entry := s.loginAttempts[ip]
	if entry.count >= 10 {
		return http.StatusTooManyRequests
	}
	if good {
		delete(s.loginAttempts, ip)
		return http.StatusOK
	}
	if entry.count == 0 {
		entry.until = now.Add(time.Minute)
	}
	entry.count++
	s.loginAttempts[ip] = entry
	return http.StatusUnauthorized
}
