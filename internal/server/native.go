package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"probex/internal/protocol"

	"github.com/coder/websocket"
)

type connectionSource uint8

const (
	nativeSocket connectionSource = iota
	agentWebSocket
	localPipe
)

func (s *Server) serveNative(ctx context.Context, conn net.Conn) {
	s.handleConnection(ctx, conn, nativeSocket)
}

func (s *Server) serveAgentWS(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	s.handleConnection(r.Context(), conn, agentWebSocket)
}

func (s *Server) handleConnection(parent context.Context, raw net.Conn, source connectionSource) {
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
	if source == nativeSocket && !s.config.AgentTCP && h.Purpose != "admin" && h.Purpose != "admin.file" {
		nativeProblem(raw, "denied", errors.New("Agent TCP transport is disabled; use ws:// or wss://"))
		return
	}
	conn := protocol.NewNativeSession(raw)
	switch h.Purpose {
	case "agent":
		s.control(ctx, conn, h, source == localPipe)
	case "data":
		s.serveNativeData(ctx, raw, h, source)
	case "register":
		s.registerNative(ctx, conn, h)
	case "agent.update":
		s.serveManualAgentUpdate(ctx, raw, h)
	case "admin.file", "admin":
		if source != nativeSocket || (h.Purpose == "admin" && h.NodeID != "") || !s.trackNativeAdmin(conn, h.Key) {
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
	} else if h.Token != "" {
		id, err = s.store.authenticateToken(h)
	} else {
		err = s.authenticateAgent(h)
	}
	if err != nil {
		s.mu.Unlock()
		code := "internal"
		if errors.Is(err, errIdentity) || errors.Is(err, sql.ErrNoRows) {
			code = "denied"
		}
		nativeProblem(conn, code, err)
		return
	}
	if s.peers[id] != nil {
		s.mu.Unlock()
		nativeProblem(conn, "denied", errors.New("node is already online; this token is in use by another Agent"))
		return
	}
	// Publish only after the authenticated Agent has received its welcome.
	if err := writeControl(ctx, conn, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: id, ReportInterval: s.settings.current().Agent.ReportInterval, MetricsOnly: true}); err != nil {
		s.mu.Unlock()
		return
	}
	if err := s.store.saveNodeInfo(id, *h.Info); err != nil {
		s.mu.Unlock()
		log.Printf("save connected node %s: %v", id, err)
		return
	}
	p := &peer{capabilities: h.Info.Capabilities, conn: conn, ctx: ctx, streams: map[string]*dataStream{}, terminals: map[string]*terminalPeer{}}
	if !local && !h.Info.UpdateDisabled {
		p.agentVersion, p.updateTarget = h.Info.AgentVersion, h.Info.UpdateTarget
		p.installUpdates = h.Info.InstallUpdates
	}
	s.peers[id] = p
	if !local && s.agentRelease.Version != "" {
		s.selectAgentRelease(id, p)
	}

	s.mu.Unlock()
	s.cancelEnrollmentExpiry(id)
	s.publishUpdate("nodes", id, "")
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
	if err := s.syncNodeForwards(id); err != nil {
		log.Printf("restore forwards for node %s: %v", id, err)
		return
	}
	s.publishUpdate("forwards", id, "")
	if local {
		s.mu.Lock()
		select {
		case <-s.localReady:
		default:
			close(s.localReady)
		}
		s.mu.Unlock()
	}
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
		} else if (m.Type == "metrics" && m.Metrics != nil) || (m.Type == "info" && m.Info != nil) {
			var info protocol.Info
			if m.Type == "metrics" {
				info = h.Info.WithMetrics(*m.Metrics)
			} else {
				info = *m.Info
				// Full reports also use the release metadata from this authenticated handshake.
				info.AgentVersion, info.UpdateTarget = h.Info.AgentVersion, h.Info.UpdateTarget
				info.UpdateDisabled, info.InstallUpdates = h.Info.UpdateDisabled, h.Info.InstallUpdates
			}
			s.mu.Lock()
			if s.peers[id] != p {
				s.mu.Unlock()
				return
			}
			forwardChanged := p.capabilities.Allows("tcp") != info.Capabilities.Allows("tcp")
			err = s.store.saveNodeInfo(id, info)
			if err == nil {
				p.capabilities = info.Capabilities
			}
			s.mu.Unlock()
			if err == nil && forwardChanged {
				err = s.syncNodeForwards(id)
				s.publishUpdate("forwards", id, "")
			}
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

const approvedTokenNode = `SELECT id FROM nodes WHERE key_hash=? AND admission='approved' AND id!=0`

// A token-authenticated control connection acknowledges durable receipt. The
// registration proof can no longer recover the token after this point.
func (s *Store) authenticateToken(h protocol.NativeHello) (string, error) {
	if !validKey(h.Token) || h.Info == nil {
		return "", errIdentity
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var id string
	tokenHash := hash(h.Token)
	err = tx.QueryRow(approvedTokenNode, tokenHash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id, err = activateToken(tx, tokenHash)
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && h.NodeID != "" && h.NodeID != id {
		return "", errIdentity
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec(`DELETE FROM registration_claims WHERE node_id=?`, id); err != nil {
		return "", err
	}
	return id, tx.Commit()
}
func (s *Server) authenticateAgent(h protocol.NativeHello) error {
	if !protocol.ValidNodeID(h.NodeID) || !validKey(h.Key) || !validName(h.Name) || h.Info == nil {
		return fmt.Errorf("%w: invalid node identity", errIdentity)
	}
	n, err := s.store.node(h.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: node not registered; request a new node token", errIdentity)
	}
	if err != nil {
		return fmt.Errorf("read node identity: %w", err)
	}
	if n.Admission != "approved" || !equal(n.KeyHash, hash(h.Key)) {
		return fmt.Errorf("%w: node %s; use the saved configuration or request a new node token", errIdentity, n.Admission)
	}
	return nil
}
