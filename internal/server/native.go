package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	"probex/internal/protocol"
)

func (s *Server) serveNative(ctx context.Context, conn net.Conn) {
	s.handleNative(ctx, conn, false)
}

// Only the built-in node's private net.Pipe may supply local=true.
func (s *Server) handleNative(parent context.Context, raw net.Conn, local bool) {
	defer raw.Close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.agents.Add(1)
	s.mu.Unlock()
	defer s.agents.Done()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.lifetime, cancel)
	defer stop()
	interrupt := context.AfterFunc(ctx, func() { raw.Close() })
	defer interrupt()
	if err := raw.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return
	}
	h, err := protocol.ReadNativeHello(raw)
	if err != nil {
		nativeProblem(raw, "invalid", err)
		return
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		return
	}
	conn := protocol.NewNativeSession(raw)
	switch h.Purpose {
	case "agent":
		s.control(ctx, conn, h, local)
	case "data":
		s.serveNativeData(ctx, raw, h, local)
	case "register":
		s.registerNative(ctx, conn, h)
	case "admin.file", "admin":
		if local || (h.Purpose == "admin" && h.NodeID != "") || !s.trackNativeAdmin(conn, h.Key) {
			nativeProblem(raw, "denied", errors.New("invalid management credentials"))
			return
		}
		defer s.untrackNativeAdmin(conn)
		if h.Purpose == "admin.file" {
			s.serveCopyFiles(ctx, conn, h)
			return
		}
		if writeControl(ctx, conn, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion}) == nil {
			s.serveAdmin(ctx, conn)
		}
	default:
		nativeProblem(raw, "invalid", errors.New("unsupported connection purpose"))
	}
}

func nativeProblem(conn net.Conn, code string, err error) {
	msg := err.Error()
	if code == "internal" {
		log.Printf("native request: %v", err)
		msg = "server operation failed"
	}
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err == nil {
		protocol.WriteFrameJSON(conn, protocol.Message{Type: "error", Code: code, Version: protocol.NativeWireVersion, Error: msg})
	}
}

func writeControl(ctx context.Context, conn *protocol.NativeSession, m any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.WriteJSON(ctx, m)
}

func (p *peer) send(ctx context.Context, m protocol.Message) error {
	return writeControl(ctx, p.conn, m)
}

func (s *Server) control(parent context.Context, conn *protocol.NativeSession, h protocol.NativeHello, local bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	id := h.NodeID
	s.mu.Lock()
	var err error
	if local {
		if id != protocol.LocalNodeID || !s.config.LocalNode || h.Info == nil || !validName(h.Name) {
			err = errIdentity
		}
	} else {
		err = s.authenticateAgent(h)
	}
	if err == nil {
		err = s.store.updateNode(id, func(n *protocol.Node) { n.Info = *h.Info; n.LastSeen = time.Now().UTC() })
	}
	if err != nil {
		s.mu.Unlock()
		code := "internal"
		if errors.Is(err, errIdentity) || errors.Is(err, errEnrollment) || errors.Is(err, sql.ErrNoRows) {
			code = "denied"
		}
		nativeProblem(conn, code, err)
		return
	}
	// Publish only after the authenticated Agent has received its welcome.
	if err := writeControl(ctx, conn, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: id, ReportInterval: s.settings.current().Agent.ReportInterval}); err != nil {
		s.mu.Unlock()
		return
	}
	p := &peer{conn: conn, ctx: ctx, streams: map[string]*dataStream{}, terminals: map[string]*terminalPeer{}}
	old := s.peers[id]
	s.peers[id] = p
	if id == protocol.LocalNodeID {
		select {
		case <-s.localReady:
		default:
			close(s.localReady)
		}
	}
	s.mu.Unlock()
	s.cancelEnrollmentExpiry(id)
	s.publishUpdate("nodes", id, "")
	if old == nil {
		s.publishUpdate("forwards", id, "")
	}
	if old != nil {
		old.conn.Close()
	}
	defer func() {
		cancel()
		s.mu.Lock()
		disconnected := s.peers[id] == p
		if disconnected {
			delete(s.peers, id)
		}
		active := p.command
		for _, t := range p.terminals {
			t.cancel()
		}
		s.mu.Unlock()
		if disconnected {
			s.publishUpdate("nodes", id, "")
			s.publishUpdate("forwards", id, "")
		}
		if active != "" {
			if err := s.unknown(active, "connection lost before result"); err != nil {
				log.Printf("persist disconnect: %v", err)
			}
		}
	}()
	for {
		var m protocol.Message
		deadline, done := context.WithTimeout(ctx, 65*time.Second)
		err := conn.ReadJSON(deadline, &m)
		done()
		if err != nil {
			return
		}
		if m.Type == "ping" {
			err = p.send(ctx, protocol.Message{Type: "pong", ReportInterval: s.settings.current().Agent.ReportInterval})
		} else if m.Type == "info" && m.Info != nil {
			err = s.store.updateNode(id, func(n *protocol.Node) { n.Info = *m.Info; n.LastSeen = time.Now().UTC() })
			if err == nil {
				s.publishUpdate("nodes", id, "")
			}
		} else if m.Type == "stream_error" {
			err = s.streamError(p, m)
		} else {
			err = s.commandMessage(p, m)
		}
		if err != nil {
			log.Printf("node message: %v", err)
			return
		}
	}
}
func (s *Server) authenticateAgent(h protocol.NativeHello) error {
	if !protocol.ValidNodeID(h.NodeID) || !validKey(h.Key) || !validName(h.Name) || h.Info == nil {
		return fmt.Errorf("%w: invalid node identity", errIdentity)
	}
	n, err := s.store.node(h.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: node not registered; use --rejoin or a new join key", errIdentity)
	}
	if err != nil {
		return fmt.Errorf("read node identity: %w", err)
	}
	if n.Admission == "invited" && h.EnrollmentToken != "" {
		return s.store.activateNode(h.NodeID, hash(h.Key), hash(h.EnrollmentToken))
	}
	if n.Admission != "approved" || !equal(n.KeyHash, hash(h.Key)) {
		return fmt.Errorf("%w: node %s; use the original state file or request a new join key", errIdentity, n.Admission)
	}
	return nil
}
