package agent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"probex/internal/files"
	"probex/internal/protocol"
	"sync"
	"time"
)

type Config struct {
	Server, Name, State, CA  string
	JoinKey, EnrollmentToken string
	Rejoin                   bool
}
type identity struct {
	ID         string `json:"id"`
	Mode       string `json:"join_mode"`
	Invitation string `json:"invitation,omitempty"`
	Key        string `json:"key"`
	Name       string `json:"name,omitempty"`
	CA         string `json:"ca_pem,omitempty"`
	Enrolled   bool   `json:"enrolled"`
}
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func loadIdentity(path, assignedID, name, ca, invitation string, rejoin bool) (identity, error) {
	var id identity
	data, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	if exists {
		if err = json.Unmarshal(data, &id); err != nil {
			return id, err
		}
		for _, value := range []string{id.Key} {
			b, e := hex.DecodeString(value)
			if e != nil || len(b) != 32 {
				return id, fmt.Errorf("invalid identity file")
			}
		}
		if !rejoin && assignedID == "" && id.ID != "" && !protocol.ValidNodeID(id.ID) {
			return id, fmt.Errorf("invalid node ID; use a new identity file")
		}
		if id.Mode != "key" && id.Mode != "request" && !rejoin && assignedID == "" {
			return id, fmt.Errorf("invalid identity format; use --rejoin or a new join key")
		}
		if name == "" {
			name = id.Name
		}
		if ca == "" {
			ca = id.CA
		}
		if assignedID != "" && (assignedID != id.ID || invitation != id.Invitation) {
			rejoin = true
		}
		if !rejoin {
			if assignedID == "" && name != id.Name {
				return id, fmt.Errorf("node name differs from saved identity; use --rejoin for a new registration")
			}
			if assignedID != "" {
				next := id
				next.Mode, next.Name, next.CA = "key", name, ca
				if next != id {
					if err := saveIdentity(path, next); err != nil {
						return id, err
					}
					id = next
				}
			}
			return id, nil
		}
	}
	if name == "" {
		return id, fmt.Errorf("first connection requires --key or --name")
	}
	id = identity{ID: assignedID, Key: protocol.RandomID(), Name: name, CA: ca, Mode: "key", Invitation: invitation}
	if id.ID == "" {
		id.Mode = "request"
	}
	if exists {
		return id, saveIdentity(path, id)
	}
	data, err = json.Marshal(id)
	if err != nil {
		return id, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return id, err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return id, err
	}
	return id, closeErr
}

func Run(ctx context.Context, c Config) error {
	if c.Server == "" || c.State == "" {
		return fmt.Errorf("explicit --server and state path required")
	}
	if _, err := protocol.ParseNativeEndpoint(c.Server); err != nil {
		return err
	}
	var assignedID, ca string
	if c.JoinKey != "" {
		join, err := protocol.DecodeEnrollment(c.JoinKey)
		if err != nil {
			return fmt.Errorf("join key is invalid; copy the complete current key from the administrator: %w", err)
		}
		if c.Name != "" && c.Name != join.Name {
			return fmt.Errorf("--name differs from join key")
		}
		assignedID, c.Name, c.EnrollmentToken, ca = join.NodeID, join.Name, join.Token, join.CA
	}
	if c.CA != "" {
		data, err := os.ReadFile(c.CA)
		if err != nil {
			return fmt.Errorf("read CA file %s: %w", c.CA, err)
		}
		ca = string(data)
		if ca == "" {
			return fmt.Errorf("CA file %s is empty; provide a PEM CA certificate", c.CA)
		}
	}
	invitation := ""
	if c.EnrollmentToken != "" {
		digest := sha256.Sum256([]byte(c.EnrollmentToken))
		invitation = hex.EncodeToString(digest[:])
	}
	id, err := loadIdentity(c.State, assignedID, c.Name, ca, invitation, c.Rejoin)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	if c.Name == "" {
		c.Name = id.Name
	}
	if c.Name == "" {
		return fmt.Errorf("node name required in the saved identity")
	}
	if ca == "" {
		ca = id.CA
	}
	id.Name, id.CA = c.Name, ca
	if id.Enrolled {
		c.EnrollmentToken = ""
	}
	dial, err := protocol.NewNativeDialer(c.Server, []byte(ca))
	if err != nil {
		return err
	}
	return run(ctx, c, id, dial, ca != "")
}

// RunLocal serves the built-in node on the server's private in-memory transport.
func RunLocal(ctx context.Context, name string, dial func(context.Context, protocol.NativeHello) (net.Conn, error)) error {
	return run(ctx, Config{Name: name}, identity{ID: protocol.LocalNodeID, Enrolled: true}, dial, false)
}

type nativeDial func(context.Context, protocol.NativeHello) (net.Conn, error)

func run(ctx context.Context, c Config, id identity, dial nativeDial, hasCA bool) error {
	var err error
	delay := time.Second
	for {
		var welcomed bool
		if !id.Enrolled && id.Mode == "request" {
			err = awaitApproval(ctx, c, &id, dial)
			if err == nil && ctx.Err() == nil {
				delay = time.Second
				continue
			}
		} else {
			welcomed, err = connect(ctx, c, id, dial)
		}
		if ctx.Err() != nil {
			return nil
		}
		var certificate *tls.CertificateVerificationError
		var record tls.RecordHeaderError
		var alert *net.OpError
		if errors.As(err, &certificate) || errors.As(err, &record) || errors.Is(err, protocol.ErrNativeALPN) || (errors.As(err, &alert) && alert.Op == "remote error") {
			return connectionError(err, hasCA)
		}
		var permanent *permanentError
		if errors.As(err, &permanent) {
			return err
		}
		if welcomed {
			delay = time.Second
			c.EnrollmentToken = ""
			id.Enrolled = true
		}
		log.Printf("connection lost: %v; reconnect in %s", connectionError(err, hasCA), delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
}

type session struct {
	fileMu      sync.Mutex
	fileService *files.Service
	streams     map[string]context.CancelFunc
	identity    identity
	ctx         context.Context
	dial        nativeDial
	conn        *protocol.NativeSession
	commandBusy chan struct{}
	wg          sync.WaitGroup
	mu          sync.Mutex
	terminals   map[string]*terminalSession
}

func connect(parent context.Context, c Config, id identity, dial nativeDial) (bool, error) {
	info := Collect(parent)
	setup, finish := context.WithTimeout(parent, 10*time.Second)
	raw, err := dial(setup, protocol.NativeHello{Purpose: "agent", NodeID: id.ID, Name: c.Name, Key: id.Key, EnrollmentToken: c.EnrollmentToken, Info: &info})
	if err != nil {
		finish()
		return false, err
	}
	conn := protocol.NewNativeSession(raw)
	defer conn.Close()
	var welcome protocol.Message
	err = conn.ReadJSON(setup, &welcome)
	finish()
	if err != nil {
		return false, err
	}
	if welcome.Type == "error" {
		return false, nativeFailure(welcome)
	}
	if welcome.Type != "welcome" || welcome.Version != protocol.NativeWireVersion || welcome.ID != id.ID {
		return false, &permanentError{fmt.Errorf("invalid server welcome for requested node")}
	}
	ctx, stop := context.WithCancel(parent)
	s := &session{ctx: ctx, conn: conn, commandBusy: make(chan struct{}, 1), streams: map[string]context.CancelFunc{}, terminals: map[string]*terminalSession{}, dial: dial, identity: id}
	defer func() {
		stop()
		conn.Close()
		s.wg.Wait()
		if s.fileService != nil {
			if err := s.fileService.Close(); err != nil {
				log.Printf("close file service: %v", err)
			}
		}
	}()
	if !id.Enrolled {
		id.Enrolled = true
		if err := saveIdentity(c.State, id); err != nil {
			return false, &permanentError{fmt.Errorf("save enrolled identity: %w", err)}
		}
	}
	log.Printf("connected as %s (%s)", c.Name, id.ID)
	pong := make(chan struct{}, 1)
	reportInterval := welcome.ReportInterval
	if reportInterval < 5 || reportInterval > 3600 {
		reportInterval = 30
	}
	intervals := make(chan int)
	initialInterval := reportInterval
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ping, done := context.WithTimeout(ctx, 10*time.Second)
				err := conn.WriteJSON(ping, protocol.Message{Type: "ping"})
				if err == nil {
					select {
					case <-pong:
					case <-ping.Done():
						err = ping.Err()
					}
				}
				done()
				if err != nil {
					stop()
					return
				}
			}
		}
	}()
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Duration(initialInterval) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case interval := <-intervals:
				ticker.Reset(time.Duration(interval) * time.Second)
			case <-ticker.C:
				info := Collect(ctx)
				if err := s.send(protocol.Message{Type: "info", Info: &info}); err != nil {
					stop()
					return
				}
			}
		}
	}()
	for {
		var m protocol.Message
		if err := conn.ReadJSON(ctx, &m); err != nil {
			return true, err
		}
		if m.Type == "revoked" {
			return true, &permanentError{fmt.Errorf("node deleted or access revoked; use --rejoin or a new join key to request admission again")}
		}
		if m.Type == "pong" {
			select {
			case pong <- struct{}{}:
			default:
			}
			if m.ReportInterval >= 5 && m.ReportInterval <= 3600 && m.ReportInterval != reportInterval {
				select {
				case intervals <- m.ReportInterval:
					reportInterval = m.ReportInterval
				case <-ctx.Done():
					return true, ctx.Err()
				}
			}
			continue
		}
		if m.Type == "stream_open" {
			if err := s.startStream(m); err != nil {
				return true, err
			}
			continue
		}
		if m.Type == "stream_close" {
			s.mu.Lock()
			cancel := s.streams[m.ID]
			s.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			continue
		}
		if m.Type == "term_resize" || m.Type == "term_close" {
			if err := s.terminalControl(m); err != nil {
				return true, err
			}
			continue
		}
		if m.Type != "exec" {
			return true, &permanentError{fmt.Errorf("unsupported server message %q", m.Type)}
		}
		if m.ID == "" || m.Command == "" || len(m.Command) > 16<<10 || m.TimeoutSeconds < 1 || m.TimeoutSeconds > protocol.MaxCommandTimeout {
			return true, &permanentError{fmt.Errorf("invalid command")}
		}
		select {
		case s.commandBusy <- struct{}{}:
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.execute(m) }()
		default:
			return true, fmt.Errorf("server sent concurrent command")
		}
	}
}
func (s *session) send(m protocol.Message) error {
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	return s.conn.WriteJSON(ctx, m)
}
