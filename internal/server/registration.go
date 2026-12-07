package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
	n, err := registerRequest(tx, name, keyHash, info, enabled, autoApprove)
	if err != nil {
		return n, err
	}
	return n, tx.Commit()
}

func registerRequest(tx *sql.Tx, name, keyHash string, info protocol.Info, enabled, autoApprove bool) (nodeRow, error) {
	n, err := readNode(tx.QueryRow(`SELECT body,key_hash FROM nodes WHERE key_hash=?`, keyHash))
	if err == nil {
		if n.JoinMode != "request" {
			return n, errIdentity
		}
		return n, nil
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
	return n, nil
}

func registrationToken(salt, proof string) string {
	mac := hmac.New(sha256.New, []byte(salt))
	mac.Write([]byte(proof))
	return hex.EncodeToString(mac.Sum(nil))
}

// A registration may disconnect after its token was committed but before the
// Agent saved the response. Its private proof and a per-node random salt let
// the server reissue the same token without storing a bearer token in SQLite.
func (s *Store) registerToken(h protocol.NativeHello, enabled, autoApprove bool) (nodeRow, string, error) {
	if h.Token != "" {
		return nodeRow{}, "", errIdentity
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var n nodeRow
	tx, err := s.db.Begin()
	if err != nil {
		return n, "", err
	}
	defer tx.Rollback()
	// Keep the lookup key for pending registrations created with an empty token.
	requestHash := hash(h.RegistrationID + ":")
	var id, salt string
	err = tx.QueryRow(`SELECT COALESCE(node_id,''),salt FROM registration_claims WHERE request_hash=?`, requestHash).Scan(&id, &salt)
	if err == nil {
		if id == "" {
			return n, "", errIdentity
		} // The pending request was removed by an administrator.
		n, err = readNode(tx.QueryRow(`SELECT body,key_hash FROM nodes WHERE id=?`, id))
		if err != nil {
			return n, "", err
		}
		return n, registrationToken(salt, h.RegistrationID), tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return n, "", err
	}
	if err = expireKeys(tx); err != nil {
		return n, "", err
	}
	salt = protocol.RandomID()
	token := registrationToken(salt, h.RegistrationID)
	// Old installations could be approved while offline. Their registration
	// proof already served as their permanent key in that format.
	n, err = readNode(tx.QueryRow(`SELECT body,key_hash FROM nodes WHERE key_hash=? AND id!=0`, hash(h.RegistrationID)))
	if errors.Is(err, sql.ErrNoRows) {
		n, err = registerRequest(tx, "", hash(token), *h.Info, enabled, autoApprove)
	} else if err == nil {
		if n.JoinMode != "request" {
			return n, "", errIdentity
		}
		if n.Admission == "approved" {
			return n, h.RegistrationID, tx.Commit()
		}
		n.KeyHash = hash(token)
		err = persistNode(tx, &n, false)
	}
	if err != nil {
		return n, "", err
	}
	if _, err = tx.Exec(`INSERT INTO registration_claims(node_id,request_hash,salt) VALUES(?,?,?)`, n.ID, requestHash, salt); err != nil {
		return n, "", err
	}
	return n, token, tx.Commit()
}

func (s *Server) registerNative(ctx context.Context, conn *protocol.NativeSession, h protocol.NativeHello) {
	newClient := h.RegistrationID != ""
	valid := validKey(h.Key) && h.Token == "" && (h.NodeID == "" || protocol.ValidNodeID(h.NodeID))
	if newClient {
		valid = validKey(h.RegistrationID) && h.NodeID == "" && h.Key == ""
	}
	if !valid || h.Info == nil || (!newClient && !validName(h.Name)) {
		nativeProblem(conn, "invalid", errors.New("invalid registration identity or name"))
		return
	}
	s.mu.Lock()
	var n nodeRow
	var err error
	var token string
	if newClient {
		n, token, err = s.store.registerToken(h, s.config.AllowRegistration, s.config.AutoApprove)
	} else if h.NodeID == "" {
		// Old Agents can resume existing reviews. All new registrations use server-issued tokens.
		n, err = s.store.registerNode(h.Name, hash(h.Key), *h.Info, false, false)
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
	if reply.Admission == "approved" {
		reply.Token = token
	}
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
		if reply.Admission == "approved" {
			reply.Token = token
		}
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
