package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/tunnel"
)

type copyWelcome struct {
	protocol.Message
	FileOwner string `json:"file_owner"`
}

// A copy connection owns its uploads on a single node. A file reply with a
// known size carries that many raw bytes. Metadata has no size until the
// Agent finishes encoding it, so those replies use the stream FIN delimiter.
func (s *Server) serveCopyFiles(ctx context.Context, conn *protocol.NativeSession, h protocol.NativeHello) {
	if !s.nodeEnabled(h.NodeID) {
		nativeProblem(conn, "denied", errors.New("invalid management credentials or node"))
		return
	}
	owner := protocol.RandomID()
	if err := writeControl(ctx, conn, copyWelcome{protocol.Message{Type: "welcome", Version: protocol.NativeWireVersion, ID: h.NodeID}, owner}); err != nil {
		return
	}
	var p *peer
	var finish func()
	uploads := false
	defer func() {
		if p == nil {
			return
		}
		defer finish()
		if !uploads || p.ctx.Err() != nil {
			return
		}
		cleanup, cancel := context.WithTimeout(s.lifetime, 5*time.Second)
		defer cancel()
		reply, body, err := s.callFile(cleanup, h.NodeID, p, files.Request{Op: "owner.cancel", Owner: owner}, nil)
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
		var reply files.Reply
		var body io.ReadCloser
		var err error
		if p == nil {
			p, finish, err = s.beginFileTask(h.NodeID, nil)
			if err == nil {
				stop := context.AfterFunc(p.ctx, func() { conn.Close() })
				defer stop()
			}
		}
		if err == nil {
			reply, body, err = s.callFile(ctx, h.NodeID, p, req, source)
		}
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

// The CLI selects the exact destination and asks about overwrites before
// starting a transfer. File contents travel only between the server and Agents.
type cliCopyParams struct {
	UploadID  string `json:"upload_id,omitempty"`
	FileOwner string `json:"file_owner,omitempty"`
	Path      string `json:"path"`
	Directory string `json:"directory"`
	Name      string `json:"name"`
	Recursive bool   `json:"recursive,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

func (s *Server) copyForCLI(ctx context.Context, req rpcRequest) (files.Reply, error) {
	var params cliCopyParams
	if err := req.decode(&params); err != nil {
		return files.Reply{}, err
	}
	if !s.nodeEnabled(req.Node) || params.Name == "" {
		return files.Reply{}, operationError(400, "invalid_request", "missing destination node or filename")
	}
	dest, finish, err := s.beginFileTask(req.Node, nil)
	if err != nil {
		return files.Reply{}, err
	}
	defer finish()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(dest.ctx, cancel)
	defer stop()
	owner := params.FileOwner
	if params.UploadID != "" || owner != "" {
		if !validKey(params.UploadID) || !validKey(owner) {
			return files.Reply{}, operationError(400, "invalid_request", "invalid upload credentials")
		}
	} else {
		owner = protocol.RandomID()
	}
	request := files.Request{SourceNode: req.Target, Path: params.Path, Destination: params.Directory, Recursive: params.Recursive, Owner: owner, ID: params.UploadID}
	reply, err := s.copyNodeFile(ctx, req.Node, dest, request, params.Name, params.Overwrite)
	var failure *files.Failure
	if errors.As(err, &failure) {
		return files.Reply{}, operationError(failure.HTTPStatus(), failure.Code, failure.Message)
	}
	return reply, err
}

func (c *copyClient) relay(source files.Entry, dest *copyClient, target string, overwrite bool, uploadID string) (files.Reply, error) {
	directory, name := ".", target
	separators := "/"
	windows := dest.node.Info.OS == "windows"
	if windows {
		separators = `/\`
	}
	if i := strings.LastIndexAny(target, separators); i >= 0 {
		directory, name = target[:i+1], target[i+1:]
	} else if windows && len(target) >= 2 && target[1] == ':' {
		directory, name = target[:2]+".", target[2:]
	}
	if !validCopyFilename(name, windows) {
		return files.Reply{}, fmt.Errorf("invalid destination filename %q", name)
	}
	params := cliCopyParams{Path: source.Path, Directory: directory, Name: name, Recursive: source.Type == "directory", Overwrite: overwrite}
	var result files.Reply
	if uploadID != "" {
		params.UploadID, params.FileOwner = uploadID, dest.fileOwner
	}
	if err := c.admin.call(c.ctx, "files.copy", dest.node.ID, c.node.ID, params, &result); err != nil {
		return result, err
	}
	if uploadID == "" {
		c.printRelay(source.Path, dest, result)
	}
	return result, nil
}

func (c *copyClient) printRelay(from string, dest *copyClient, result files.Reply) {
	fmt.Fprintf(os.Stdout, "copied %s:%s -> %s:%s (%d bytes)\n", c.node.Name, from, dest.node.Name, result.Path, result.Size)
}

func dialCopy(ctx context.Context, admin *adminClient, node string) (*protocol.NativeSession, string, error) {
	setup, finish := context.WithTimeout(ctx, 10*time.Second)
	defer finish()
	raw, err := protocol.DialNative(setup, admin.endpoint, admin.ca, protocol.NativeHello{Purpose: "admin.file", Key: admin.password, NodeID: node})
	if err != nil {
		return nil, "", err
	}
	conn := protocol.NewNativeSession(raw)
	var reply copyWelcome
	if err = conn.ReadJSON(setup, &reply); err != nil {
		conn.Close()
		return nil, "", err
	}
	if reply.Type != "welcome" || reply.Version != protocol.NativeWireVersion || reply.ID != node {
		conn.Close()
		return nil, "", fmt.Errorf("file handshake rejected: %s", reply.Error)
	}
	return conn, reply.FileOwner, nil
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
