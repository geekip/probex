package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/tunnel"
)

// A copy connection owns its uploads on a single node. A file reply with a
// known size carries that many raw bytes. Metadata has no size until the
// Agent finishes encoding it, so those replies use the stream FIN delimiter.
func (s *Server) serveCopyFiles(ctx context.Context, conn *protocol.NativeSession, h protocol.NativeHello) {
	if !s.nodeEnabled(h.NodeID) {
		nativeProblem(conn, "denied", errors.New("invalid management credentials or node"))
		return
	}
	if err := writeControl(ctx, conn, protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: h.NodeID}); err != nil {
		return
	}
	owner := protocol.RandomID()
	uploads := false
	defer func() {
		if !uploads {
			return
		}
		cleanup, cancel := context.WithTimeout(s.lifetime, 5*time.Second)
		defer cancel()
		reply, body, err := s.callFile(cleanup, h.NodeID, files.Request{Op: "owner.cancel", Owner: owner}, nil)
		if body != nil {
			body.Close()
		}
		if err == nil && reply.Failure != nil {
			err = reply.Failure
		}
		if err != nil && cleanup.Err() == nil {
			log.Printf("close copy uploads: %v", err)
		}
	}()
	for {
		var req files.Request
		if err := conn.ReadJSON(ctx, &req); err != nil {
			return
		}
		req.Owner = owner
		source := &io.LimitedReader{R: conn}
		switch req.Op {
		case "stat", "list", "mkdir", "read", "upload.commit", "upload.cancel":
		case "upload.begin":
			uploads = true
		case "upload.write":
			if req.Length < 0 || req.Length > files.UploadChunk {
				return
			}
			source.N = req.Length
		default:
			if conn.WriteJSON(ctx, files.Reply{Failure: &files.Failure{Code: "invalid_request", Message: "unknown copy operation"}}) != nil {
				return
			}
			continue
		}
		reply, body, err := s.callFile(ctx, h.NodeID, req, source)
		if _, drainErr := io.Copy(io.Discard, source); drainErr != nil || source.N != 0 {
			if body != nil {
				body.Close()
			}
			return
		}
		if err != nil {
			reply = files.Reply{Failure: &files.Failure{Code: "node_unavailable", Message: err.Error()}}
		}
		err = conn.WriteJSON(ctx, reply)
		if err == nil && body != nil && reply.Failure == nil {
			switch {
			case reply.Length < 0:
				stream := tunnel.New(context.Background(), conn)
				if _, err = io.Copy(stream, body); err == nil {
					err = stream.CloseWrite()
				}
			case reply.Length > 0:
				_, err = io.CopyN(conn, body, reply.Length)
			}
		}
		if body != nil {
			body.Close()
		}
		if err != nil {
			return
		}
	}
}

func dialCopy(ctx context.Context, admin *adminClient, node string) (*protocol.NativeSession, error) {
	setup, finish := context.WithTimeout(ctx, 10*time.Second)
	defer finish()
	raw, err := protocol.DialNative(setup, admin.endpoint, admin.ca, protocol.NativeHello{Purpose: "admin.file", Key: admin.password, NodeID: node})
	if err != nil {
		return nil, err
	}
	conn := protocol.NewNativeSession(raw)
	var reply protocol.Message
	if err = conn.ReadJSON(setup, &reply); err != nil {
		conn.Close()
		return nil, err
	}
	if reply.Type != "welcome" || reply.Version != protocol.NativeWireVersion || reply.ID != node {
		conn.Close()
		return nil, fmt.Errorf("file handshake rejected: %s", reply.Error)
	}
	return conn, nil
}

func (c *copyClient) file(req files.Request, upload io.Reader, receive func(files.Reply, io.Reader) error) (files.Reply, error) {
	var reply files.Reply
	if err := c.conn.WriteJSON(c.ctx, req); err != nil {
		return reply, err
	}
	if upload != nil {
		if _, err := io.CopyN(c.conn, upload, req.Length); err != nil {
			c.conn.Close()
			return reply, err
		}
	}
	if err := c.conn.ReadJSON(c.ctx, &reply); err != nil {
		return reply, err
	}
	if reply.Failure != nil {
		return reply, reply.Failure
	}
	var body io.Reader
	if reply.Length < 0 {
		body = tunnel.New(context.Background(), c.conn)
	} else {
		body = io.LimitReader(c.conn, reply.Length)
	}
	var receiveErr error
	if receive != nil {
		receiveErr = receive(reply, body)
	}
	_, drainErr := io.Copy(io.Discard, body)
	return reply, errors.Join(receiveErr, drainErr)
}
