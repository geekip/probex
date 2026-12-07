package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"probex/internal/protocol"
	"probex/internal/release"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coder/websocket"
)

type Config struct {
	Password          string
	TrustedProxies    []netip.Prefix
	AgentTCP          bool
	AllowRegistration bool
	AutoApprove       bool
	EnrollmentTTL     time.Duration
	LocalNode         bool
	DisableWeb        bool
	settings          *settingsStore
	releaseSource     *release.Source
}
type peer struct {
	capabilities             *protocol.AgentCapabilities
	installUpdates, updating bool
	agentVersion             string
	updateTarget             string
	pendingRelease           *cachedRelease
	fileTasks                int
	uploadOwners             map[string]string // Pending Web uploads, indexed by Agent upload ID.

	ctx       context.Context
	streams   map[string]*dataStream
	conn      *protocol.NativeSession
	command   string
	terminals map[string]*terminalPeer
}
type Server struct {
	agentDownloadCtx     context.Context
	cancelAgentDownloads context.CancelFunc
	releaseCache         map[string]*cachedRelease
	restarting           bool
	agentRelease         release.Component
	updates              updateHub
	filesMu              sync.Mutex
	fileOwners           map[string]*fileOwner

	downloads     map[string]*downloadTask
	forwardsMu    sync.Mutex
	forwardOpsMu  sync.Mutex
	forwards      map[string]*forwardRuntime
	store         *Store
	config        Config
	settings      *settingsStore
	auth          authentication
	mu            sync.Mutex
	peers         map[string]*peer
	sessions      map[string]time.Time
	loginAttempts map[string]loginFailures
	enrollments   map[string]*time.Timer
	terminals     map[*websocket.Conn]string
	agents        sync.WaitGroup
	reviews       map[string]map[chan string]struct{}
	lifetime      context.Context
	stop          context.CancelFunc
	localCancel   context.CancelFunc
	localReady    chan struct{}
	localDone     chan struct{}
	closed        bool
}

func New(store *Store, config Config) (*Server, error) {
	if config.Password == "" {
		return nil, fmt.Errorf("management password required")
	}
	if config.EnrollmentTTL == 0 {
		config.EnrollmentTTL = 24 * time.Hour
	}
	if config.EnrollmentTTL < 0 {
		return nil, fmt.Errorf("enrollment TTL must be positive")
	}
	if config.settings == nil {
		defaults := defaultDiskConfig()
		defaults.Security.Password = config.Password
		config.settings = &settingsStore{data: defaults}
	}
	s := &Server{store: store, config: config, settings: config.settings, peers: map[string]*peer{}, forwards: map[string]*forwardRuntime{}}
	if !config.DisableWeb {
		s.sessions = make(map[string]time.Time)
		s.loginAttempts = make(map[string]loginFailures)
		s.terminals = make(map[*websocket.Conn]string)
		s.fileOwners = make(map[string]*fileOwner)
		s.downloads = make(map[string]*downloadTask)
		s.auth.challenges = make(map[string]time.Time)
	}
	s.auth.native = make(map[*protocol.NativeSession]struct{})
	// The built-in node restores its own rules after reporting this launch's permissions.
	list, err := store.forwards(false, "")
	if err != nil {
		return nil, err
	}
	nodes, err := store.nodes(config.LocalNode)
	if err != nil {
		return nil, err
	}
	s.enrollments = make(map[string]*time.Timer)
	s.reviews = make(map[string]map[chan string]struct{})
	s.lifetime, s.stop = context.WithCancel(context.Background())
	s.pruneHistory()
	s.agents.Add(1)
	go func() {
		defer s.agents.Done()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.pruneHistory()
			case <-s.lifetime.Done():
				return
			}
		}
	}()
	for _, f := range list {
		if !f.disabled {
			sockets, err := listenForward(f, forwardSockets{})
			s.startForward(f, sockets, err)
		}
	}
	if config.LocalNode {
		if err := s.startLocalNode(); err != nil {
			s.Close()
			return nil, err
		}
	}
	for _, node := range nodes {
		if node.Admission == "invited" && node.KeyExpiresAt != nil {
			s.scheduleEnrollmentExpiry(node.ID, *node.KeyExpiresAt)
		}
	}

	return s, nil
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if !s.config.AgentTCP {
		mux.HandleFunc("GET "+protocol.AgentWebSocketPath, s.serveAgentWS)
	}
	if s.config.DisableWeb {
		return mux
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": s.sessionID(r) != ""})
	})
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.browserOnly(s.logout))
	mux.HandleFunc("GET /ws/files", s.browserOnly(s.webFiles))
	mux.HandleFunc("GET /ws/manage", s.browserOnly(s.fileSession))
	mux.HandleFunc("GET /ws/terminal/{node}", s.browserOnly(func(w http.ResponseWriter, r *http.Request) {
		s.terminal(w, r, r.PathValue("node"))
	}))
	mux.HandleFunc("GET /api/downloads/{id}", s.browserOnly(func(w http.ResponseWriter, r *http.Request) {
		s.downloadAPI(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/nodes/{node}/preview", s.browserOnly(s.servePreview))
	mux.HandleFunc("/api/", http.NotFound)
	mux.HandleFunc("/ws/", http.NotFound)
	mux.Handle("/", http.HandlerFunc(s.page))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write response: %v", err)
	}
}
func problem(w http.ResponseWriter, r *http.Request, status int, message string) {
	writeWebProblem(w, r, status, "", message)
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxMessage)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		problem(w, r, 400, "invalid JSON body")
		return false
	}
	return true
}
func equal(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}
func hash(value string) string { h := sha256.Sum256([]byte(value)); return hex.EncodeToString(h[:]) }
func (s *Server) sameOrigin(r *http.Request) bool {
	return s.originRejection(r) == ""
}

func (s *Server) originRejection(r *http.Request) string {
	u, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "invalid_origin"
	}
	scheme := "http"
	if s.secureRequest(r) {
		scheme = "https"
	}
	if u.Scheme != scheme {
		return "scheme_mismatch expected_scheme=" + scheme
	}
	if !strings.EqualFold(u.Host, r.Host) {
		requestHost := url.URL{Host: r.Host}
		if strings.EqualFold(u.Hostname(), requestHost.Hostname()) && u.Port() != requestHost.Port() {
			return "port_mismatch"
		}
		return "host_mismatch"
	}
	return ""
}
func (s *Server) secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Values("X-Forwarded-Proto")
	if len(proto) != 1 || proto[0] != "https" {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := peer.Addr().Unmap()
	if ip.IsLoopback() {
		return true
	}
	local, _ := r.Context().Value(localProxyAddressesKey{}).(map[netip.Addr]struct{})
	if _, ok := local[ip]; ok {
		return true
	}
	for _, network := range s.config.TrustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) sessionCookieName(r *http.Request) string {
	if s.secureRequest(r) {
		return "probex_session"
	}
	return "probex_session_http"
}

type sessionKey struct{}

func validName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}
func validKey(key string) bool { b, err := hex.DecodeString(key); return err == nil && len(b) == 32 }
func (s *Server) unknown(id, reason string) error {
	var nodeID string
	err := s.store.updateCommand(id, func(c *protocol.Command) {
		if !protocol.Terminal(c.Status) {
			nodeID = c.NodeID
			now := time.Now().UTC()
			c.Status = "unknown"
			c.Error = reason
			c.FinishedAt = &now
		}
	})
	if err == nil && nodeID != "" {
		s.publishUpdate("commands", nodeID, id)
	}
	// Node deletion may remove the record while disconnect cleanup is in flight.
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	s.stop()
	for id, timer := range s.enrollments {
		timer.Stop()
		delete(s.enrollments, id)
	}
	if s.localCancel != nil {
		s.localCancel()
	}
	list := make([]*peer, 0, len(s.peers))
	for _, p := range s.peers {
		list = append(list, p)
	}
	s.mu.Unlock()
	for _, p := range list {
		p.conn.Close()
	}
	if !s.config.DisableWeb {
		s.stopFileSessions("")
	}
	s.forwardOpsMu.Lock()
	s.stopNodeForwards("")
	s.forwardOpsMu.Unlock()
	s.agents.Wait()
	if s.localDone != nil {
		<-s.localDone
	}
}
