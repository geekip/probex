package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/release"
	"sync"
	"time"
)

type Config struct {
	ConfigPath, Server, Token string
	UpdateDisabled            bool
	TerminalDisabled          bool
	CommandDisabled           bool
	FileManagerDisabled       bool
	ForwardDisabled           bool
	registrationID, localName string
	registrationConfig        *diskConfig
	skipTLSVerify             bool
	caPEM                     []byte
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func Run(ctx context.Context, c Config) error {
	var err error
	c, err = c.prepare()
	if err != nil {
		return err
	}
	dial, err := protocol.NewAgentDialer(c.Server, c.caPEM, c.skipTLSVerify)
	if err != nil {
		return fmt.Errorf("configure Agent TLS (ca_file): %w", err)
	}
	return run(ctx, c, "", dial)
}

// RunLocal serves the built-in node over the server's private in-memory connection.
func RunLocal(ctx context.Context, name string, c Config, dial func(context.Context, protocol.NativeHello) (net.Conn, error)) error {
	c.localName = name
	return run(ctx, c, protocol.LocalNodeID, dial)
}

type nativeDial func(context.Context, protocol.NativeHello) (net.Conn, error)

func run(ctx context.Context, c Config, nodeID string, dial nativeDial) error {
	var err error
	delay := time.Second
	hostInfo := c.collectHostInfo(ctx)
	for {
		var welcomed bool
		if c.registrationID != "" {
			err = awaitApproval(ctx, &c, hostInfo, dial)
			if err == nil && ctx.Err() == nil {
				delay = time.Second
				continue
			}
		} else {
			welcomed, err = connect(ctx, c, hostInfo, nodeID, dial)
		}
		if errors.Is(err, release.ErrRestart) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		var certificate *tls.CertificateVerificationError
		var record tls.RecordHeaderError
		var alert *net.OpError
		if errors.As(err, &certificate) || errors.As(err, &record) || errors.Is(err, http.ErrSchemeMismatch) || errors.Is(err, protocol.ErrAgentUpgrade) || errors.Is(err, protocol.ErrNativeALPN) || (errors.As(err, &alert) && alert.Op == "remote error") {
			return connectionError(err)
		}
		var permanent *permanentError
		if errors.As(err, &permanent) {
			return err
		}
		if welcomed {
			delay = time.Second
		}
		log.Printf("connection lost: %v; reconnect in %s", connectionError(err), delay)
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
	updateTarget        string // Empty for built-in nodes and when updates are disabled.
	updating, installed bool
	stop                context.CancelFunc
	fileMu              sync.Mutex
	fileService         *files.Service
	streams             map[string]context.CancelFunc // nil after stream_close, until the worker exits
	streamWorkers       sync.WaitGroup                // non-release streams, drained before installation
	nodeID, token       string
	capabilities        *protocol.AgentCapabilities
	ctx                 context.Context
	dial                nativeDial
	conn                *protocol.NativeSession
	commandBusy         chan struct{}
	wg                  sync.WaitGroup
	mu                  sync.Mutex
	terminals           map[string]*terminalSession
}

func connect(parent context.Context, c Config, hostInfo protocol.Info, nodeID string, dial nativeDial) (welcomed bool, result error) {
	info := c.helloInfo(parent, hostInfo)
	setup, finish := context.WithTimeout(parent, 10*time.Second)
	raw, err := dial(setup, protocol.NativeHello{Purpose: "agent", NodeID: nodeID, Name: c.localName, Token: c.Token, Info: &info})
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
	if welcome.Type != "welcome" || welcome.Version != protocol.NativeWireVersion || (nodeID == "" && !protocol.ValidNodeID(welcome.ID) || nodeID != "" && welcome.ID != nodeID) {
		return false, &permanentError{fmt.Errorf("invalid server welcome for requested node")}
	}
	ctx, stop := context.WithCancel(parent)
	s := &session{
		ctx: ctx, stop: stop, conn: conn, dial: dial, nodeID: welcome.ID, token: c.Token,
		commandBusy: make(chan struct{}, 1), streams: map[string]context.CancelFunc{},
		terminals: map[string]*terminalSession{}, capabilities: info.Capabilities,
	}
	if info.InstallUpdates {
		s.updateTarget = info.UpdateTarget
	}
	defer func() {
		stop()
		conn.Close()
		s.wg.Wait()
		if s.installed {
			result = release.ErrRestart
		}
		if s.fileService != nil {
			if err := s.fileService.Close(); err != nil {
				log.Printf("close file service: %v", err)
			}
		}
	}()
	log.Printf("connected as node %s", welcome.ID)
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
				metrics := collectMetrics(ctx)
				report := protocol.Message{Type: "metrics", Metrics: &metrics}
				if !welcome.MetricsOnly {
					info := hostInfo.WithMetrics(metrics)
					report = protocol.Message{Type: "info", Info: &info}
				}
				if err := s.send(report); err != nil {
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
			return true, &permanentError{fmt.Errorf("node deleted or access revoked; configure a new token or clear token to request admission again")}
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
			if cancel := s.streams[m.ID]; cancel != nil {
				cancel()
				s.streams[m.ID] = nil
			}
			s.mu.Unlock()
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
		s.mu.Lock()
		updating := s.updating
		s.mu.Unlock()
		if updating || !s.capabilities.Allows("exec") {
			message := "command disabled by Agent configuration"
			if updating {
				message = "agent is updating"
			}
			if err := s.send(protocol.Message{Type: "result", ID: m.ID, Error: message}); err != nil {
				return true, err
			}
			continue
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
