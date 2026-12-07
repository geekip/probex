package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"probex/internal/protocol"
	"probex/internal/tunnel"
	"time"
)

var errFilesDisabled = errors.New("file management is disabled on this agent")

type streamResult struct {
	stream *tunnel.Stream
	err    error
}
type dataStream struct {
	purpose, ticket string
	expires         time.Time
	ctx             context.Context
	result          chan streamResult
}

func (s *Server) openStream(ctx context.Context, nodeID string, m protocol.Message) (*tunnel.Stream, error) {
	return s.openPeerStream(ctx, nodeID, m, nil)
}

// Multi-step file operations and releases belong to one authenticated session.
func (s *Server) openPeerStream(ctx context.Context, nodeID string, m protocol.Message, expected *peer) (*tunnel.Stream, error) {
	ctx, cancel := context.WithCancel(ctx)
	d := &dataStream{purpose: m.Purpose, ticket: protocol.RandomID(), expires: time.Now().Add(10 * time.Second), ctx: ctx, result: make(chan streamResult, 1)}
	id := protocol.RandomID()
	ticket := d.ticket
	timer := time.NewTimer(time.Until(d.expires))
	defer timer.Stop()
	s.mu.Lock()
	p := s.peers[nodeID]
	if p == nil || p.ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		return nil, errors.New("node offline")
	}
	if !p.capabilities.Allows(m.Purpose) {
		s.mu.Unlock()
		cancel()
		if m.Purpose == "file" {
			return nil, errFilesDisabled
		}
		return nil, fmt.Errorf("%s is disabled on this agent", m.Purpose)
	}
	if s.restarting || (expected != nil && p != expected) || (m.Purpose != "release" && p.updating) {
		s.mu.Unlock()
		cancel()
		return nil, errors.New("node or server updating, or session changed")
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		cancel()
		return nil, err
	}
	p.streams[id] = d
	s.mu.Unlock()
	stopPeer := context.AfterFunc(p.ctx, cancel)
	cleanup := func() {
		cancel()
		stopPeer()
		if p.ctx.Err() == nil {
			if err := p.send(p.ctx, protocol.Message{Type: "stream_close", ID: id}); err != nil {
				p.conn.Close()
			}
		}
		s.mu.Lock()
		delete(p.streams, id)
		s.deliverAgentRelease(nodeID, p)
		s.mu.Unlock()
	}
	m.Type, m.ID, m.Ticket = "stream_open", id, ticket
	if err := p.send(p.ctx, m); err != nil {
		cleanup()
		return nil, err
	}
	var result streamResult
	select {
	case result = <-d.result:
	case <-ctx.Done():
		result.err = ctx.Err()
	case <-timer.C:
		result.err = errors.New("stream setup timed out")
	}
	if result.err != nil {
		cleanup()
		return nil, result.err
	}
	go func() {
		select {
		case <-ctx.Done():
			result.stream.Close()
		case <-result.stream.Done():
		}
		cleanup()
	}()
	return result.stream, nil
}

func (s *Server) streamError(p *peer, m protocol.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := p.streams[m.ID]
	// Cancellation can cross an in-flight result on the control connection.
	if d != nil && d.ticket != "" {
		d.ticket = ""
		d.result <- streamResult{err: fmt.Errorf("%s: %s", d.purpose, m.Error)}
	}
	return nil
}

func (s *Server) serveNativeData(ctx context.Context, conn net.Conn, h protocol.NativeHello, source connectionSource) {
	if source == localPipe {
		if h.NodeID != protocol.LocalNodeID {
			nativeProblem(conn, "denied", errors.New("invalid built-in identity"))
			return
		}
	} else {
		token := h.Token
		if token == "" {
			token = h.Key
		}
		if !protocol.ValidNodeID(h.NodeID) || !validKey(token) {
			nativeProblem(conn, "denied", errors.New("invalid node credentials"))
			return
		}
		node, err := s.store.node(h.NodeID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (node.Admission != "approved" || !equal(node.KeyHash, hash(token)))) {
			nativeProblem(conn, "denied", errors.New("invalid node credentials"))
			return
		}
		if err != nil {
			nativeProblem(conn, "internal", err)
			return
		}
	}
	s.mu.Lock()
	p := s.peers[h.NodeID]
	var d *dataStream
	if p != nil {
		d = p.streams[h.StreamID]
	}
	valid := !s.closed && d != nil && d.ctx.Err() == nil && p.ctx.Err() == nil && h.StreamPurpose == d.purpose && d.ticket != "" && equal(h.Ticket, d.ticket) && time.Now().Before(d.expires)
	if valid {
		d.ticket = ""
	}
	s.mu.Unlock()
	if !valid {
		nativeProblem(conn, "denied", errors.New("invalid or expired stream ticket"))
		return
	}
	reply := protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: h.NodeID}
	if err := writeControl(d.ctx, protocol.NewNativeSession(conn), reply); err != nil {
		d.result <- streamResult{err: err}
		return
	}
	stream := tunnel.New(d.ctx, conn)
	defer stream.Close()
	d.result <- streamResult{stream: stream}
	var keepalive <-chan time.Time
	if source == agentWebSocket && d.purpose == "terminal" {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		keepalive = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.ctx.Done():
			return
		case <-stream.Done():
			return
		case <-keepalive:
			// NetConn sends an empty WebSocket message. Proxies see traffic,
			// while the Agent's NetConn reader delivers no bytes to the PTY.
			if _, err := conn.Write(nil); err != nil {
				return
			}
		}
	}
}
