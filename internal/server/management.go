package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"

	"probex/internal/protocol"
)

type rpcRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Node   string          `json:"node,omitempty"`
	Target string          `json:"target,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }
func operationError(status int, code, msg string) *rpcError {
	return &rpcError{status, code, msg}
}

func classifyError(err error) *rpcError {
	var failure *rpcError
	switch {
	case errors.As(err, &failure):
		return failure
	case errors.Is(err, sql.ErrNoRows):
		return operationError(404, "not_found", "not found")
	case errors.Is(err, errNameExists):
		return operationError(409, "name_exists", err.Error())
	case errors.Is(err, errAdmission):
		return operationError(409, "admission", err.Error())
	case errors.Is(err, errIdentity):
		return operationError(403, "denied", err.Error())
	case errors.Is(err, context.Canceled):
		return operationError(409, "canceled", "operation canceled")
	default:
		log.Printf("management operation: %v", err)
		return operationError(500, "internal", "server operation failed")
	}
}

func (req rpcRequest) decode(dst any) error {
	d := json.NewDecoder(bytes.NewReader(req.Params))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return operationError(400, "invalid_params", "invalid operation parameters")
	}
	return nil
}

func (s *Server) nodesWithStatus() ([]protocol.Node, error) {
	// Read the reported version and connection status from the same handshake.
	s.mu.Lock()
	defer s.mu.Unlock()
	nodes, err := s.store.nodes(s.config.LocalNode)
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		nodes[i].SetStatus(s.peers[nodes[i].ID] != nil)
	}
	return nodes, nil
}

func (s *Server) nodeWithStatus(id string) (protocol.Node, error) {
	if !s.nodeEnabled(id) {
		return protocol.Node{}, sql.ErrNoRows
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.store.node(id)
	if err != nil {
		return protocol.Node{}, err
	}
	n.SetStatus(s.peers[id] != nil)
	return n.Node, nil
}

func (s *Server) renameNode(id, name string) (protocol.Node, error) {
	if !validName(name) {
		return protocol.Node{}, operationError(400, "invalid_name", "invalid node name")
	}
	if _, err := s.store.changeNode(id, func(tx *sql.Tx, n *nodeRow) error {
		if n.Name == name {
			return nil
		}
		if err := checkLocalNodeName(tx, id, name); err != nil {
			return err
		}
		n.Name = name
		return nil
	}); err != nil {
		return protocol.Node{}, err
	}
	s.publishUpdate("nodes", id, "")
	return s.nodeWithStatus(id)
}

func (s *Server) operation(req rpcRequest) (any, error) {
	var named struct {
		Name string `json:"name"`
	}
	switch req.Method {
	case "settings.get":
		return s.settings.current(), nil
	case "settings.update", "settings.reset":
		var current settings
		var err error
		if req.Method == "settings.reset" {
			current, err = s.settings.reset()
		} else {
			current, err = s.settings.update(req.Params)
		}
		if err == nil {
			s.pruneHistory()
			s.publishUpdate("settings", "", "")
		}
		return current, err
	case "nodes.list":
		return s.nodesWithStatus()
	case "nodes.add":
		if err := req.decode(&named); err != nil {
			return nil, err
		}
		return s.inviteNode("", named.Name)
	case "commands.get":
		c, err := s.store.command(req.Target)
		if err == nil && !s.nodeEnabled(c.NodeID) {
			return nil, sql.ErrNoRows
		}
		return c, err
	case "forwards.list":
		return s.listForwards(req.Node)
	case "forwards.remove":
		return nil, s.removeForward(req.Target)
	case "forwards.create", "forwards.update":
		var input struct {
			NodeID     string `json:"node_id"`
			Name       string `json:"name"`
			Protocol   string `json:"protocol"`
			ListenAddr string `json:"listen_addr"`
			TargetHost string `json:"target_host"`
			TargetPort int    `json:"target_port"`
		}
		if err := req.decode(&input); err != nil {
			return nil, err
		}
		if req.Method == "forwards.update" && !protocol.ValidNodeID(req.Target) {
			return nil, operationError(400, "invalid_forward", "invalid forward ID")
		}
		id := ""
		if req.Method == "forwards.update" {
			id = req.Target
		}
		return s.saveForward(id, Forward{NodeID: input.NodeID, Name: input.Name, Protocol: input.Protocol, ListenAddr: input.ListenAddr, TargetHost: input.TargetHost, TargetPort: input.TargetPort})
	}
	if !s.nodeEnabled(req.Node) {
		return nil, sql.ErrNoRows
	}
	switch req.Method {
	case "nodes.get":
		return s.nodeWithStatus(req.Node)
	case "commands.summary":
		return s.store.commandSummary(req.Node, req.Target)
	case "forwards.get":
		return s.forwardWithStatus(req.Node, req.Target)
	case "nodes.rename":
		if err := req.decode(&named); err != nil {
			return nil, err
		}
		return s.renameNode(req.Node, named.Name)
	case "nodes.remove", "nodes.enroll":
		if req.Node == protocol.LocalNodeID {
			return nil, operationError(403, "built_in_node", "operation unavailable for the built-in node")
		}
		if req.Method == "nodes.enroll" {
			return s.inviteNode(req.Node, "")
		}
		return nil, s.removeNode(req.Node)
	case "nodes.approve":
		return s.decideReview(req.Node, "approve")
	case "nodes.reject":
		return s.decideReview(req.Node, "reject")
	case "commands.start":
		var in commandInput
		if err := req.decode(&in); err != nil {
			return nil, err
		}
		return s.startCommand(req.Node, in)
	case "commands.history":
		if _, err := s.store.node(req.Node); err != nil {
			return nil, err
		}
		var in struct {
			Offset int `json:"offset"`
		}
		if len(req.Params) > 0 {
			if err := req.decode(&in); err != nil {
				return nil, err
			}
		}
		if in.Offset < 0 {
			return nil, operationError(400, "invalid_offset", "invalid offset")
		}
		return s.store.history(req.Node, in.Offset)
	case "commands.clear":
		if _, err := s.store.node(req.Node); err != nil {
			return nil, err
		}
		s.mu.Lock()
		err := s.store.clearHistory(req.Node)
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		s.publishUpdate("commands", req.Node, "")
		return s.store.history(req.Node, 0)
	}
	return nil, operationError(404, "unknown_method", "unknown management operation")
}

func (s *Server) removeNode(id string) error {
	s.forwardOpsMu.Lock()
	defer s.forwardOpsMu.Unlock()
	s.mu.Lock()
	err := s.store.deleteNode(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	p := s.peers[id]
	delete(s.peers, id)
	s.notifyReviewLocked(id, "deleted")
	if p != nil {
		if p.command != "" {
			s.publishUpdate("commands", id, p.command)
		}
		p.command = ""
		for _, t := range p.terminals {
			t.cancel()
		}
	}
	s.mu.Unlock()
	if p != nil {
		p.send(p.ctx, protocol.Message{Type: "revoked", Error: "node deleted; set a new node token or clear token to request admission again"})
		p.conn.Close()
	}
	s.cancelEnrollmentExpiry(id)
	s.removeNodeFileTasks(id)
	s.stopNodeForwards(id)
	s.publishUpdate("nodes", id, "")
	s.publishUpdate("forwards", id, "")
	return nil
}
