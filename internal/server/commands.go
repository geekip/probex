package server

import (
	"fmt"
	"probex/internal/protocol"
	"strings"
	"time"
)

type commandInput struct {
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (s *Server) startCommand(nodeID string, body commandInput) (protocol.Command, error) {
	if body.TimeoutSeconds == 0 {
		body.TimeoutSeconds = s.settings.current().Server.CommandTimeout
	}
	if strings.TrimSpace(body.Command) == "" || len(body.Command) > 16<<10 || body.TimeoutSeconds < 1 || body.TimeoutSeconds > protocol.MaxCommandTimeout {
		return protocol.Command{}, operationError(400, "invalid_command", "command or timeout outside limits")
	}
	c := protocol.Command{ID: protocol.RandomID(), NodeID: nodeID, Command: body.Command, TimeoutSeconds: body.TimeoutSeconds, Status: "queued", Stdout: []byte{}, Stderr: []byte{}, CreatedAt: time.Now().UTC()}
	s.mu.Lock()
	p := s.peers[nodeID]
	if p == nil || p.command != "" || p.updating || s.restarting {
		s.mu.Unlock()
		return protocol.Command{}, operationError(409, "node_busy", "node offline or command busy")
	}
	if !p.capabilities.Allows("exec") {
		s.mu.Unlock()
		return protocol.Command{}, operationError(403, "command_disabled", "command execution is disabled on this agent")
	}
	if err := s.store.insertCommand(c); err != nil {
		s.mu.Unlock()
		return protocol.Command{}, err
	}
	p.command = c.ID
	s.mu.Unlock()
	s.publishUpdate("commands", nodeID, c.ID)
	if err := p.send(p.ctx, protocol.Message{Type: "exec", ID: c.ID, Command: c.Command, TimeoutSeconds: c.TimeoutSeconds}); err != nil {
		if saved := s.unknown(c.ID, "delivery result unknown"); saved != nil {
			return protocol.Command{}, saved
		}
		p.conn.Close()
		return protocol.Command{}, operationError(409, "delivery_unknown", "delivery result unknown; do not automatically repeat")
	}
	return c, nil
}

func (s *Server) commandMessage(p *peer, m protocol.Message) error {
	if m.Type == "term_started" || m.Type == "term_exit" {
		return s.terminalMessage(p, m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := p.command
	if active == "" || m.ID != active {
		return fmt.Errorf("unexpected command result")
	}
	if m.Type != "started" && m.Type != "output" && m.Type != "result" {
		return fmt.Errorf("unknown message type")
	}
	if m.Type == "output" && (m.Stream != "stdout" && m.Stream != "stderr") {
		return fmt.Errorf("invalid output stream")
	}
	var nodeID string
	err := s.store.updateCommand(m.ID, func(c *protocol.Command) {
		if protocol.Terminal(c.Status) {
			return
		}
		now := time.Now().UTC()
		switch m.Type {
		case "started":
			nodeID = c.NodeID
			c.Status = "running"
			c.StartedAt = &now
		case "output":
			remaining := protocol.MaxOutput - len(c.Stdout) - len(c.Stderr)
			data := m.Data
			if len(data) > remaining {
				data = data[:remaining]
				c.Truncated = true
			}
			if m.Stream == "stdout" {
				c.Stdout = append(c.Stdout, data...)
			} else {
				c.Stderr = append(c.Stderr, data...)
			}
			if len(data) != 0 {
				nodeID = c.NodeID
			}
		case "result":
			nodeID = c.NodeID
			c.ExitCode = m.ExitCode
			c.Error = m.Error
			c.Truncated = c.Truncated || m.Truncated
			c.FinishedAt = &now
			c.Status = "failed"
			if m.TimedOut {
				c.Status = "timed_out"
			} else if m.ExitCode != nil && *m.ExitCode == 0 && m.Error == "" {
				c.Status = "succeeded"
			}
		}
	})
	if err == nil && nodeID != "" {
		if m.Type == "output" {
			scope := updateScope{Topic: "commands", NodeID: nodeID}
			event := scope.event("output")
			event.ID = m.ID
			s.publishChange(scope, event)
		} else {
			s.publishUpdate("commands", nodeID, m.ID)
		}
	}
	if err == nil && m.Type == "result" {
		if p.command == m.ID {
			p.command = ""
			s.deliverAgentRelease(nodeID, p)
		}
	}
	return err
}
