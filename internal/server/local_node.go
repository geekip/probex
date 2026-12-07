package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"probex/internal/agent"
	"probex/internal/protocol"
	"time"
)

const localNodeName = "Probexd-Local"

func (s *Server) nodeEnabled(id string) bool {
	if id == protocol.LocalNodeID {
		return s.config.LocalNode
	}
	return protocol.ValidNodeID(id)
}

// Ordinary nodes already share a unique index for names that are in use.
// Include the built-in node here, including while it is disabled.
func checkLocalNodeName(tx *sql.Tx, id, name string) error {
	local := id == protocol.LocalNodeID
	if !local && name == localNodeName {
		return errNameExists
	}
	var taken bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM nodes
		WHERE name=? AND id!=? AND admission!='deleted' AND (id=0 OR ?))`,
		name, id, local).Scan(&taken)
	if err == nil && taken {
		return errNameExists
	}
	return err
}

func (s *Store) ensureLocalNode() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := readNode(tx.QueryRow(`SELECT body,key_hash FROM nodes WHERE id=0`))
	create := errors.Is(err, sql.ErrNoRows)
	if create {
		now := time.Now().UTC()
		n.Node = protocol.Node{ID: protocol.LocalNodeID, Name: localNodeName, JoinMode: "local", Admission: "approved", CreatedAt: now, JoinedAt: &now}
	} else if err != nil {
		return err
	}

	// Preserve legacy remote names so name-based CLI commands keep their target.
	original := n.Name
	err = checkLocalNodeName(tx, n.ID, n.Name)
	if errors.Is(err, errNameExists) && n.Name != localNodeName {
		n.Name = localNodeName
		err = checkLocalNodeName(tx, n.ID, n.Name)
	}
	for suffix := 1; errors.Is(err, errNameExists); suffix++ {
		n.Name = fmt.Sprintf("%s-%d", localNodeName, suffix)
		err = checkLocalNodeName(tx, n.ID, n.Name)
	}
	if err != nil {
		return err
	}

	if create {
		body, err := json.Marshal(n.Node)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO nodes(id,name,admission,key_hash,body) VALUES(?,?,?,'',?)`, n.ID, n.Name, n.Admission, string(body))
		if err != nil {
			return err
		}
	} else if n.Name != original {
		if err := persistNode(tx, &n, false); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if n.Name != original {
		log.Printf("built-in node name %q conflicts with another node; using %q", original, n.Name)
	}
	return nil
}

func (s *Server) startLocalNode() error {
	if err := s.store.ensureLocalNode(); err != nil {
		return fmt.Errorf("create built-in node: %w", err)
	}
	node, err := s.store.node(protocol.LocalNodeID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.localCancel = cancel
	s.localReady = make(chan struct{})
	s.localDone = make(chan struct{})
	local := s.settings.data.InternalAgent
	cfg := agent.Config{
		TerminalDisabled:    !local.EnableTerminal,
		CommandDisabled:     !local.EnableCommand,
		ForwardDisabled:     !local.EnableForward,
		FileManagerDisabled: !local.EnableFileManager,
	}
	go func() {
		defer close(s.localDone)
		dial := func(setup context.Context, hello protocol.NativeHello) (net.Conn, error) {
			client, server := net.Pipe()
			go s.handleConnection(ctx, server, localPipe)
			interrupt := context.AfterFunc(setup, func() { client.Close() })
			err := protocol.WriteNativeHello(client, hello)
			if !interrupt() {
				return nil, setup.Err()
			}
			if err != nil {
				client.Close()
				return nil, err
			}
			return client, nil
		}
		if err := agent.RunLocal(ctx, node.Name, cfg, dial); err != nil {
			log.Printf("built-in node: %v", err)
		}
	}()

	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-s.localReady:
		return nil
	case <-s.localDone:
		return fmt.Errorf("built-in node stopped before startup")
	case <-timer.C:
		return fmt.Errorf("built-in node startup timed out")
	}
}
