package server

import (
	"database/sql"
	"probex/internal/protocol"
	"time"
)

func (s *Store) saveEnrollment(n *nodeRow, tokenHash string, expires time.Time, create bool) error {
	if !create {
		_, err := s.changeNode(n.ID, func(tx *sql.Tx, current *nodeRow) error {
			if current.JoinMode != "key" || (current.Admission != "invited" && current.Admission != "expired") {
				return errAdmission
			}
			current.Admission = "invited"
			current.KeyExpiresAt = &expires
			_, err := tx.Exec(`INSERT INTO enrollments(node_id,token_hash,expires_at) VALUES(?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,expires_at=excluded.expires_at`, current.ID, tokenHash, expires.UTC().Format(timestampFormat))
			return err
		})
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = expireKeys(tx); err != nil {
		return err
	}
	n.JoinMode = "key"
	n.Admission = "invited"
	n.KeyExpiresAt = &expires
	if err = persistNode(tx, n, true); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO enrollments(node_id,token_hash,expires_at) VALUES(?,?,?)`, n.ID, tokenHash, expires.UTC().Format(timestampFormat)); err != nil {
		return err
	}
	return tx.Commit()
}

// The first control connection promotes the same token from a pending
// enrollment to the permanent node credential in one transaction.
func activateToken(tx *sql.Tx, tokenHash string) (string, error) {
	now := time.Now().UTC()
	n, err := readNode(tx.QueryRow(`SELECT n.body,n.key_hash FROM enrollments e JOIN nodes n ON n.id=e.node_id
		WHERE e.token_hash=? AND e.expires_at>? AND n.admission='invited'`, tokenHash, now.Format(timestampFormat)))
	if err != nil {
		return "", err
	}
	n.Admission = "approved"
	n.JoinedAt = &now
	n.KeyExpiresAt = nil
	n.KeyHash = tokenHash
	if err := persistNode(tx, &n, false); err != nil {
		return "", err
	}
	_, err = tx.Exec(`DELETE FROM enrollments WHERE node_id=?`, n.ID)
	return n.ID, err
}

type invitation struct {
	Node      protocol.Node `json:"node"`
	Token     string        `json:"token"`
	ExpiresAt time.Time     `json:"expires_at"`
}

func (s *Server) inviteNode(id, name string) (invitation, error) {
	var n nodeRow
	var err error
	create := id == ""
	if create {
		if !validName(name) {
			return invitation{}, operationError(400, "invalid_name", "invalid node name")
		}
		n = nodeRow{Node: protocol.Node{Name: name, CreatedAt: time.Now().UTC()}}
	} else {
		n, err = s.store.node(id)
		if err != nil {
			return invitation{}, err
		}
	}
	token := protocol.RandomID()
	expires := time.Now().UTC().Add(s.config.EnrollmentTTL)
	if err = s.store.saveEnrollment(&n, hash(token), expires, create); err != nil {
		return invitation{}, err
	}
	n, err = s.store.node(n.ID)
	if err != nil {
		return invitation{}, err
	}
	n.SetStatus(false)
	s.scheduleEnrollmentExpiry(n.ID, expires)
	s.publishUpdate("nodes", n.ID, "")
	return invitation{n.Node, token, expires}, nil
}
func (s *Server) scheduleEnrollmentExpiry(id string, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if previous := s.enrollments[id]; previous != nil {
		previous.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(expires), func() {
		s.mu.Lock()
		current := s.enrollments[id] == timer
		if current {
			delete(s.enrollments, id)
		}
		s.mu.Unlock()
		if current {
			s.publishUpdate("nodes", id, "")
		}
	})
	s.enrollments[id] = timer
}

func (s *Server) cancelEnrollmentExpiry(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if timer := s.enrollments[id]; timer != nil {
		timer.Stop()
		delete(s.enrollments, id)
	}
}
