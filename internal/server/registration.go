package server

import (
	"context"
	"database/sql"
	"errors"
	"probex/internal/protocol"
	"time"
)

var errRegistrationClosed = errors.New("registration disabled")

func (s *Store) registerNode(name, keyHash string, info protocol.Info, enabled, autoApprove bool) (nodeRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nodeRow{}, err
	}
	defer tx.Rollback()
	if err = expireKeys(tx); err != nil {
		return nodeRow{}, err
	}
	n, err := readNode(tx.QueryRow(`SELECT body,key_hash FROM nodes WHERE key_hash=?`, keyHash))
	if err == nil {
		if n.JoinMode != "request" {
			return n, errIdentity
		}
		return n, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return n, err
	}
	if !enabled {
		return n, errRegistrationClosed
	}
	n = nodeRow{Node: protocol.Node{Name: name, JoinMode: "request", Admission: "review", Info: info, CreatedAt: time.Now().UTC()}, KeyHash: keyHash}
	if autoApprove {
		n.Admission = "approved"
		n.JoinedAt = &n.CreatedAt
	}
	if err = persistNode(tx, &n, true); err != nil {
		return n, err
	}
	return n, tx.Commit()
}

func (s *Server) registerNative(ctx context.Context, conn *protocol.NativeSession, h protocol.NativeHello) {
	if !validKey(h.Key) || !validName(h.Name) || h.Info == nil || h.NodeID != "" && !protocol.ValidNodeID(h.NodeID) {
		nativeProblem(conn, "invalid", errors.New("invalid registration identity or name"))
		return
	}
	s.mu.Lock()
	var n nodeRow
	var err error
	if h.NodeID == "" {
		n, err = s.store.registerNode(h.Name, hash(h.Key), *h.Info, s.config.AllowRegistration, s.config.AutoApprove)
	} else {
		n, err = s.store.node(h.NodeID)
		if err == nil && (n.JoinMode != "request" || !equal(n.KeyHash, hash(h.Key))) {
			err = errIdentity
		}
	}
	if err != nil {
		s.mu.Unlock()
		code := "internal"
		if errors.Is(err, errRegistrationClosed) || errors.Is(err, errIdentity) || errors.Is(err, errNameExists) || errors.Is(err, sql.ErrNoRows) {
			code = "denied"
		}
		nativeProblem(conn, code, err)
		return
	}
	// Subscribe under the same lock used to publish approval or deletion.
	var decision chan string
	if n.Admission == "review" {
		decision = make(chan string, 1)
		if s.reviews[n.ID] == nil {
			s.reviews[n.ID] = make(map[chan string]struct{})
		}
		s.reviews[n.ID][decision] = struct{}{}
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.reviews[n.ID], decision)
			if len(s.reviews[n.ID]) == 0 {
				delete(s.reviews, n.ID)
			}
		}()
	}
	s.mu.Unlock()
	if h.NodeID == "" {
		s.publishUpdate("nodes", n.ID, "")
	}
	reply := protocol.Message{Type: "registration", ID: n.ID, Version: protocol.NativeWireVersion, Admission: n.Admission}
	if writeControl(ctx, conn, reply) != nil || decision == nil {
		return
	}

	// A pending node may only receive its decision. EOF also releases its waiter.
	disconnected := make(chan struct{})
	go func() { var b [1]byte; conn.Read(b[:]); close(disconnected) }()
	select {
	case <-ctx.Done():
	case <-disconnected:
	case reply.Admission = <-decision:
		writeControl(ctx, conn, reply)
	}
}

func (s *Server) notifyReviewLocked(id, admission string) {
	for decision := range s.reviews[id] {
		decision <- admission
	}
	delete(s.reviews, id)
}

func (s *Server) decideReview(id, action string) (protocol.Node, error) {
	n, err := s.store.changeNode(id, func(_ *sql.Tx, n *nodeRow) error {
		if n.JoinMode != "request" || n.Admission != "review" {
			return errAdmission
		}
		n.Admission = "rejected"
		if action == "approve" {
			now := time.Now().UTC()
			n.Admission = "approved"
			n.JoinedAt = &now
		}
		return nil
	})
	if err != nil {
		return protocol.Node{}, err
	}
	s.mu.Lock()
	s.notifyReviewLocked(id, n.Admission)
	s.mu.Unlock()
	n.SetStatus(false)
	s.publishUpdate("nodes", id, "")
	return n.Node, nil
}
