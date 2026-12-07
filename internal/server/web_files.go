package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/webtext"
)

const browserFileChunk = 32 << 10

type filePacket struct {
	kind websocket.MessageType
	data []byte
}

type browserPackets interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
}

type browserReadQueue struct {
	browserPackets
	packets <-chan filePacket
}

func (q browserReadQueue) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case packet := <-q.packets:
		return packet.kind, packet.data, nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

type webFilePipe struct {
	ctx       context.Context
	conn      browserPackets
	part      []byte
	remaining int64
}

func (p *webFilePipe) next() (filePacket, error) {
	kind, data, err := p.conn.Read(p.ctx)
	return filePacket{kind, data}, err
}

func (p *webFilePipe) Read(dst []byte) (int, error) {
	if p.remaining == 0 {
		return 0, io.EOF
	}
	if len(p.part) == 0 {
		packet, err := p.next()
		if err != nil {
			return 0, err
		}
		if packet.kind != websocket.MessageBinary || len(packet.data) == 0 || len(packet.data) > browserFileChunk || int64(len(packet.data)) > p.remaining {
			return 0, errors.New("invalid file upload chunk")
		}
		p.part = packet.data
	}
	n := copy(dst, p.part)
	p.part = p.part[n:]
	p.remaining -= int64(n)
	if len(p.part) == 0 {
		if err := writeBrowserJSON(p.ctx, p.conn, map[string]string{"type": "ack"}); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (p *webFilePipe) chunk(data []byte) error {
	if err := p.conn.Write(p.ctx, websocket.MessageBinary, data); err != nil {
		return err
	}
	packet, err := p.next()
	if err != nil {
		return err
	}
	if packet.kind != websocket.MessageText || string(packet.data) != "ack" {
		return errors.New("invalid file acknowledgement")
	}
	return nil
}

func (p *webFilePipe) reply(kind string, reply files.Reply) error {
	if reply.Failure != nil {
		failure := webFileFailure(webChinese(p.ctx), *reply.Failure)
		return p.writeProblem(failure.HTTPStatus(), failure.Code, failure.Message)
	}
	return writeBrowserJSON(p.ctx, p.conn, struct {
		Type  string      `json:"type"`
		Reply files.Reply `json:"reply"`
	}{kind, reply})
}
func (p *webFilePipe) problem(status int, code, msg string) error {
	return p.writeProblem(status, code, webtext.Message(webChinese(p.ctx), code, msg))
}

func (p *webFilePipe) writeProblem(status int, code, msg string) error {
	return writeBrowserJSON(p.ctx, p.conn, map[string]any{"type": "error", "status": status, "code": code, "error": msg})
}

type uploadKey struct{ node, id string }

func (s *Server) webFiles(w http.ResponseWriter, r *http.Request) {
	owner := s.requestFileOwner(w, r)
	if owner == nil {
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(protocol.MaxMessage)
	ctx, cancel := context.WithCancel(owner.ctx)
	defer cancel()
	interrupt := context.AfterFunc(ctx, func() { conn.CloseNow() })
	defer interrupt()
	setup, finish := context.WithTimeout(ctx, 10*time.Second)
	var request struct {
		Node    string        `json:"node"`
		Request files.Request `json:"request"`
	}
	err = wsjson.Read(setup, conn, &request)
	finish()
	if err != nil {
		return
	}
	packets := make(chan filePacket)
	go func() {
		defer cancel()
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			select {
			case packets <- filePacket{kind, data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	s.serveWebFile(ctx, cancel, owner, browserReadQueue{conn, packets}, request.Node, request.Request)
}

func (s *Server) serveWebFile(ctx context.Context, cancel context.CancelFunc, owner *fileOwner, conn browserPackets, node string, req files.Request) {
	pipe := webFilePipe{ctx: ctx, conn: conn, remaining: req.Length}
	if !s.nodeEnabled(node) {
		pipe.problem(404, "not_found", "node not found")
		return
	}
	switch req.Op {
	case "node.copy", "download.read", "list", "stat", "resolve", "link.get", "link.create", "link.edit", "permissions.get", "permissions.set", "create", "mkdir", "rename", "copy", "remove", "batch", "text.read", "text.preview", "text.save", "text.create", "name.available", "upload.begin", "upload.write", "upload.commit", "upload.cancel", "upload.status":
	default:
		pipe.problem(400, "invalid_request", "unsupported browser file operation")
		return
	}
	if (req.Op == "text.save" || req.Op == "text.create") && (req.Length < 0 || req.Length > 3*files.TextWriteLimit) {
		pipe.problem(413, "text_too_large", "text save exceeds the UTF-8 input limit")
		return
	}
	peer, finish, err := s.beginFileTask(node, nil)
	if err != nil {
		f := classifyError(err)
		pipe.problem(f.Status, f.Code, f.Message)
		return
	}
	defer finish()
	stopPeer := context.AfterFunc(peer.ctx, cancel)
	defer stopPeer()
	if req.Op == "upload.write" && (req.Length < 0 || req.Length > files.UploadChunk) {
		pipe.problem(400, "invalid_request", "invalid upload chunk length")
		return
	}
	key := uploadKey{node, req.ID}
	s.filesMu.Lock()
	switch req.Op {
	case "upload.write":
		if owner.writes[key] != nil {
			s.filesMu.Unlock()
			pipe.problem(409, "offset_conflict", "upload write in progress")
			return
		}
		owner.writes[key] = cancel
		defer func() { s.filesMu.Lock(); delete(owner.writes, key); s.filesMu.Unlock() }()
	case "upload.cancel":
		if stop := owner.writes[key]; stop != nil {
			stop()
		}
	}
	s.filesMu.Unlock()
	req.Owner = owner.id
	s.filesMu.Lock()
	owner.nodes[node] = true
	s.filesMu.Unlock()
	var reply files.Reply
	var body io.ReadCloser
	switch req.Op {
	case "node.copy":
		reply, err = s.copyNodeFile(ctx, node, peer, req, "", false)
		body = http.NoBody
		var failure *files.Failure
		var problem *rpcError
		switch {
		case errors.As(err, &failure):
			pipe.reply("start", files.Reply{Failure: failure})
			return
		case errors.As(err, &problem):
			pipe.problem(problem.Status, problem.Code, problem.Message)
			return
		}
	case "text.preview":
		reply, body, err = s.callFile(ctx, node, peer, files.Request{
			Op: "read", Path: req.Path, Owner: req.Owner, Length: files.TextReadLimit,
		}, nil)
	case "download.read":
		reply, body, err = s.openBlobDownload(ctx, owner, node, req.ID)
		if err != nil {
			f := classifyError(err)
			pipe.problem(f.Status, f.Code, f.Message)
			return
		}
	default:
		reply, body, err = s.callFile(ctx, node, peer, req, &pipe)
	}
	if err != nil {
		pipe.problem(502, "node_unavailable", err.Error())
		return
	}
	defer body.Close()
	if reply.Failure == nil && reply.Upload != nil {
		s.mu.Lock()
		switch req.Op {
		case "upload.begin":
			if owner.ctx.Err() == nil {
				if peer.uploadOwners == nil {
					peer.uploadOwners = make(map[string]string)
				}
				peer.uploadOwners[reply.Upload.ID] = owner.id
			}
		case "upload.commit", "upload.cancel":
			delete(peer.uploadOwners, req.ID)
		}
		s.mu.Unlock()
	}
	if err := pipe.reply("start", reply); err != nil || reply.Failure != nil {
		return
	}
	if req.Op == "text.read" {
		for {
			b, err := files.ReadTextChunk(body)
			if err == io.EOF {
				break
			}
			if err != nil {
				pipe.problem(502, "read_failed", err.Error())
				return
			}
			if err := pipe.chunk(b); err != nil {
				return
			}
		}
		reply = files.Reply{}
		if err := protocol.ReadFrameJSON(body, &reply); err != nil {
			pipe.problem(502, "read_failed", err.Error())
			return
		}
	} else {
		var sent int64
		var observer *batchChanges
		batchDone := false
		if req.Op == "batch" && req.Action != "stat" {
			observer = &batchChanges{server: s, node: node, req: req}
			defer func() {
				if !batchDone {
					s.publishFiles(node, req.Owner, []fileChange{{Kind: "invalidate"}})
				}
			}()
		}
		var source io.Reader = body
		if reply.Length == -1 && (req.Op == "batch" || req.Op == "list") {
			source = &webFileRecords{ctx: ctx, input: bufio.NewReaderSize(body, browserFileChunk)}
		}
		b := make([]byte, browserFileChunk)
		for {
			n, err := source.Read(b)
			if n > 0 {
				if observer != nil {
					observer.observe(b[:n])
				}
				if pipe.chunk(b[:n]) != nil {
					return
				}
				sent += int64(n)
			}
			if err != nil {
				if err != io.EOF || reply.Length >= 0 && sent != reply.Length {
					pipe.problem(502, "read_failed", "incomplete file response")
					return
				}
				break
			}
		}
		batchDone = true
	}
	pipe.reply("done", reply)
}
