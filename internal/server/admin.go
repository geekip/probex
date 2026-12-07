package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"probex/internal/protocol"
)

type rpcReply struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Result  json.RawMessage `json:"result,omitempty"`
	Failure *rpcError       `json:"error,omitempty"`
	Stream  string          `json:"stream,omitempty"`
	Data    []byte          `json:"data,omitempty"`
}

// Large snapshots share the control frame bound with small operations.
func sendResult(id string, value any, failure error, send func(rpcReply) error) error {
	r := rpcReply{ID: id, Type: "response"}
	if failure != nil {
		r.Failure = classifyError(failure)
		return send(r)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) <= protocol.ChunkSize {
		r.Result = data
	} else {
		for len(data) > 0 {
			n := min(len(data), protocol.ChunkSize)
			if err := send(rpcReply{ID: id, Type: "part", Data: data[:n]}); err != nil {
				return err
			}
			data = data[n:]
		}
	}
	return send(r)
}

func (s *Server) serveAdmin(parent context.Context, conn *protocol.NativeSession) {
	ctx, cancel := context.WithCancel(parent)
	var streams sync.WaitGroup
	defer func() { cancel(); conn.Close(); streams.Wait() }()
	send := func(reply rpcReply) error { return writeControl(ctx, conn, reply) }
	for {
		var req rpcRequest
		if err := conn.ReadJSON(ctx, &req); err != nil {
			return
		}
		if req.ID == "" || len(req.ID) > 128 {
			return
		}
		if req.Method == "files.copy" {
			streams.Go(func() {
				result, err := s.copyForCLI(ctx, req)
				if sendResult(req.ID, result, err, send) != nil {
					conn.Close()
				}
			})
			continue
		}
		if req.Method == "commands.exec" {
			req.Method = "commands.start"
			result, err := s.operation(req)
			if err != nil {
				if sendResult(req.ID, nil, err, send) != nil {
					return
				}
				continue
			}
			command := result.(protocol.Command)
			if err := send(rpcReply{ID: req.ID, Type: "started", Data: []byte(command.ID)}); err != nil {
				return
			}
			streams.Go(func() {
				final, err := s.followCommand(ctx, command, func(stream string, b []byte) error {
					return send(rpcReply{ID: req.ID, Type: "output", Stream: stream, Data: b})
				})
				if sendResult(req.ID, final, err, send) != nil {
					conn.Close()
				}
			})
			continue
		}
		result, err := s.operation(req)
		if sendResult(req.ID, result, err, send) != nil {
			return
		}
	}
}

func (s *Server) followCommand(ctx context.Context, c protocol.Command, emit func(string, []byte) error) (protocol.Command, error) {
	hub := &s.updates
	wake := make(chan struct{}, 1)
	hub.mu.Lock()
	if hub.commands == nil {
		hub.commands = make(map[string]chan struct{})
	}
	hub.commands[c.ID] = wake
	hub.mu.Unlock()
	defer func() { hub.mu.Lock(); delete(hub.commands, c.ID); hub.mu.Unlock() }()
	var stdout, stderr int
	output := func(stream string, data []byte) error {
		for len(data) > 0 {
			n := min(len(data), protocol.ChunkSize)
			if err := emit(stream, data[:n]); err != nil {
				return err
			}
			data = data[n:]
		}
		return nil
	}
	for {
		current, err := s.store.command(c.ID)
		if err != nil {
			return c, err
		}
		if err := output("stdout", current.Stdout[stdout:]); err != nil {
			return c, err
		}
		if err := output("stderr", current.Stderr[stderr:]); err != nil {
			return c, err
		}
		if protocol.Terminal(current.Status) {
			current.Stdout = nil
			current.Stderr = nil
			return current, nil
		}
		stdout, stderr = len(current.Stdout), len(current.Stderr)
		select {
		case <-wake:
		case <-ctx.Done():
			return c, ctx.Err()
		}
	}
}

type adminClient struct {
	conn     *protocol.NativeSession
	endpoint string
	password string
	ca       []byte
}

func dialAdmin(ctx context.Context, endpoint, password, caFile string) (*adminClient, error) {
	var ca []byte
	var err error
	if caFile != "" {
		ca, err = os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
	}
	setup, finish := context.WithTimeout(ctx, 10*time.Second)
	defer finish()
	raw, err := protocol.DialNative(setup, endpoint, ca, protocol.NativeHello{Purpose: "admin", Key: password})
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", endpoint, err)
	}
	conn := protocol.NewNativeSession(raw)
	var reply protocol.Message
	if err := conn.ReadJSON(setup, &reply); err != nil {
		conn.Close()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("management handshake with %s closed: check the native address and TLS scheme: %w", endpoint, err)
		}
		return nil, fmt.Errorf("management handshake with %s: %w", endpoint, err)
	}
	if reply.Type != "welcome" || reply.Version != protocol.NativeWireVersion {
		conn.Close()
		if reply.Error != "" {
			return nil, errors.New(reply.Error)
		}
		return nil, errors.New("invalid management handshake")
	}
	return &adminClient{conn, endpoint, password, ca}, nil
}

func (c *adminClient) call(ctx context.Context, method, node, target string, params, result any) error {
	return c.request(ctx, method, node, target, params, result, nil)
}
func (c *adminClient) request(ctx context.Context, method, node, target string, params, result any, event func(rpcReply) error) error {
	req := rpcRequest{ID: protocol.RandomID(), Method: method, Node: node, Target: target}
	if params != nil {
		p, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = p
	}
	if err := c.conn.WriteJSON(ctx, req); err != nil {
		return err
	}
	var parts bytes.Buffer
	for {
		var r rpcReply
		if err := c.conn.ReadJSON(ctx, &r); err != nil {
			return err
		}
		if r.ID != req.ID {
			return errors.New("unexpected management response ID")
		}
		switch r.Type {
		case "started", "output":
			if event == nil {
				return fmt.Errorf("unexpected management event %q", r.Type)
			}
			if err := event(r); err != nil {
				return err
			}
		case "part":
			parts.Write(r.Data)
		case "response":
			if r.Failure != nil {
				return r.Failure
			}
			if result == nil {
				return nil
			}
			if parts.Len() > 0 {
				return json.Unmarshal(parts.Bytes(), result)
			}
			return json.Unmarshal(r.Result, result)
		default:
			return fmt.Errorf("unexpected management response %q", r.Type)
		}
	}
}

func commandOutput(reply rpcReply) error {
	if reply.Type == "started" {
		return nil
	}
	var out io.Writer
	switch reply.Stream {
	case "stdout":
		out = os.Stdout
	case "stderr":
		out = os.Stderr
	default:
		return errors.New("invalid command output stream")
	}
	_, err := out.Write(reply.Data)
	return err
}
