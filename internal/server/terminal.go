package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"probex/internal/protocol"
	"probex/internal/webtext"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Limit each terminal to 128 KiB of unacknowledged output (16 × ChunkSize).
const terminalOutputWindow = 16

type terminalPeer struct {
	id     string
	cancel context.CancelFunc
	events chan protocol.Message
	exit   chan protocol.Message
}

func (t *terminalPeer) event(m protocol.Message) {
	select {
	case t.events <- m:
	default:
		t.cancel()
	}
}
func (s *Server) reserveTerminal(nodeID string, cancel context.CancelFunc) (*peer, *terminalPeer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[nodeID]
	if s.closed || p == nil || p.ctx.Err() != nil || len(p.terminals) >= protocol.MaxTerminals {
		return nil, nil, operationError(409, "terminal_unavailable", "node offline or terminal limit reached (8)")
	}
	if !p.capabilities.Allows("terminal") {
		return nil, nil, operationError(403, "terminal_disabled", "terminal is disabled on this agent")
	}
	t := &terminalPeer{id: protocol.RandomID(), cancel: cancel, events: make(chan protocol.Message, 16), exit: make(chan protocol.Message, 1)}
	p.terminals[t.id] = t
	s.agents.Add(1)
	return p, t, nil
}

func (s *Server) releaseTerminal(p *peer, terminal *terminalPeer) {
	s.mu.Lock()
	delete(p.terminals, terminal.id)
	s.mu.Unlock()
	s.agents.Done()
}

func (s *Server) terminal(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Header.Get("Origin") != "" && !s.sameOrigin(r) {
		problem(w, r, 403, "origin rejected")
		return
	}
	base, _ := withWebLanguage(r.Context(), r)
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	sessionID, _ := ctx.Value(sessionKey{}).(string)
	s.mu.Lock()
	expiry := s.sessions[sessionID]
	s.mu.Unlock()
	if sessionID != "" {
		if !time.Now().Before(expiry) {
			problem(w, r, 401, "login expired")
			return
		}
		var deadline context.CancelFunc
		ctx, deadline = context.WithDeadline(ctx, expiry)
		defer deadline()
	}
	p, terminal, err := s.reserveTerminal(nodeID, cancel)
	if err != nil {
		failure := classifyError(err)
		fileProblem(w, r, failure.Status, failure.Code, failure.Message)
		return
	}
	defer s.releaseTerminal(p, terminal)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(protocol.MaxMessage)
	s.mu.Lock()
	if sessionID != "" {
		if _, ok := s.sessions[sessionID]; !ok {
			s.mu.Unlock()
			return
		}
		s.terminals[conn] = sessionID
	}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.terminals, conn); s.mu.Unlock() }()
	stopSocket := context.AfterFunc(ctx, func() { conn.CloseNow() })
	defer stopSocket()
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ping, done := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(ping)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	s.runBrowserTerminal(ctx, cancel, conn, nodeID, r.URL.Query().Get("cwd"), p, terminal, false)
}

func (s *Server) serveWebTerminal(ctx context.Context, cancel context.CancelFunc, conn browserPackets, nodeID, cwd string) {
	p, terminal, err := s.reserveTerminal(nodeID, cancel)
	if err != nil {
		writeBrowserJSON(ctx, conn, protocol.Message{Type: "term_exit", Error: webtext.Message(webChinese(ctx), classifyError(err).Code, err.Error())})
		return
	}
	defer s.releaseTerminal(p, terminal)
	s.runBrowserTerminal(ctx, cancel, conn, nodeID, cwd, p, terminal, true)
}

func (s *Server) runBrowserTerminal(ctx context.Context, cancel context.CancelFunc, conn browserPackets, nodeID, cwd string, p *peer, t *terminalPeer, shared bool) {
	stopPeer := context.AfterFunc(p.ctx, cancel)
	defer stopPeer()
	stream, err := s.openStream(ctx, nodeID, protocol.Message{Purpose: "terminal", Target: t.id, Cols: 80, Rows: 24, CWD: cwd})
	if err != nil {
		writeBrowserJSON(ctx, conn, protocol.Message{Type: "term_exit", ID: t.id, Error: webtext.Message(webChinese(ctx), "terminal_start_failed", err.Error())})
		return
	}
	stopStream := context.AfterFunc(ctx, func() { stream.Close() })
	defer stopStream()
	if shared && writeBrowserJSON(ctx, conn, protocol.Message{Type: "term_ready", ID: t.id}) != nil {
		stream.Close()
		return
	}
	var workers sync.WaitGroup
	defer func() { cancel(); stream.Close(); workers.Wait() }()
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-t.events:
				if err := writeBrowserJSON(ctx, conn, m); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	ack := make(chan struct{}, terminalOutputWindow)
	go func() {
		defer workers.Done()
		waitAck := func() bool {
			select {
			case <-ack:
				return true
			case <-ctx.Done():
				return false
			}
		}
		data := make([]byte, protocol.ChunkSize)
		pending := 0
		for {
			if pending == terminalOutputWindow {
				if !waitAck() {
					return
				}
				pending--
			}
			n, err := stream.Read(data)
			if n > 0 {
				if err := conn.Write(ctx, websocket.MessageBinary, data[:n]); err != nil {
					cancel()
					return
				}
				pending++
			}
			if err != nil {
				if err != io.EOF {
					cancel()
					return
				}
				break
			}
		}
		// All output must be parsed before telling the browser the shell exited.
		for range pending {
			if !waitAck() {
				return
			}
		}
		select {
		case result := <-t.exit:
			code := result.Code
			if code == "" {
				code = "terminal_failed"
			}
			result.Error = webtext.Message(webChinese(ctx), code, result.Error)
			if stream.CloseWrite() == nil && writeBrowserJSON(ctx, conn, result) == nil {
				if legacy, ok := conn.(*websocket.Conn); ok {
					legacy.Close(websocket.StatusNormalClosure, "shell exited")
				}
			}
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		kind, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageBinary {
			if len(b) > protocol.ChunkSize {
				return
			}
			if _, err := stream.Write(b); err != nil {
				return
			}
			if shared && writeBrowserJSON(ctx, conn, protocol.Message{Type: "term_input_ack"}) != nil {
				return
			}
			continue
		}
		if string(b) == "ack" {
			select {
			case ack <- struct{}{}:
			default:
			}
			continue
		}
		var m protocol.Message
		if err := json.Unmarshal(b, &m); err != nil {
			return
		}
		switch m.Type {
		case "resize":
			if m.Cols < 1 || m.Cols > 1000 || m.Rows < 1 || m.Rows > 1000 {
				return
			}
			m.Type = "term_resize"
		case "close":
			m.Type = "term_close"
		default:
			return
		}
		m.ID = t.id
		if ctx.Err() != nil {
			return
		}
		if err := p.send(p.ctx, m); err != nil {
			p.conn.Close()
			return
		}
	}
}
func (s *Server) terminalMessage(p *peer, m protocol.Message) error {
	s.mu.Lock()
	t := p.terminals[m.ID]
	if t != nil && m.Type == "term_exit" {
		delete(p.terminals, m.ID)
	}
	s.mu.Unlock()
	// Results may cross cancellation or peer replacement in flight.
	if t == nil {
		return nil
	}
	if m.Type == "term_exit" {
		t.exit <- m
	} else {
		t.event(m)
	}
	return nil
}
