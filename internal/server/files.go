package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log"
	"mime"
	"net/http"
	pathpkg "path"
	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/webtext"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type fileOwner struct {
	writes       map[uploadKey]context.CancelFunc
	notices      chan fileEvent
	id, session  string
	remote, host string
	protected    bool
	conn         *websocket.Conn
	ctx          context.Context
	cancel       context.CancelFunc
	nodes        map[string]bool
	writer       *browserWriter
}
type fileEvent struct {
	Topic    string        `json:"topic,omitempty"`
	Download *download     `json:"download,omitempty"`
	Type     string        `json:"type"`
	ID       string        `json:"id,omitempty"`
	NodeID   string        `json:"node_id,omitempty"`
	Upload   *files.Upload `json:"upload,omitempty"`
	Error    string        `json:"error,omitempty"`
	Changes  []fileChange  `json:"changes,omitempty"`
	Self     bool          `json:"self,omitempty"`
}

func (s *Server) fileSession(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" && !s.sameOrigin(r) {
		fileProblem(w, r, 403, "unauthorized", "origin rejected")
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		problem(w, r, 503, "server stopping")
		return
	}
	s.agents.Add(1)
	sessionID, _ := r.Context().Value(sessionKey{}).(string)
	expiry := s.sessions[sessionID]
	s.mu.Unlock()
	defer s.agents.Done()
	base, lang := withWebLanguage(r.Context(), r)
	ctx, cancel := context.WithDeadline(base, expiry)
	defer cancel()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(protocol.MaxMessage)
	writer := &browserWriter{ctx: ctx, conn: conn, control: make(chan browserWrite, 64), bulk: make(chan browserWrite, webStreamLimit)}
	owner := &fileOwner{id: protocol.RandomID(), session: sessionID, remote: r.RemoteAddr, host: r.Host, protected: s.protectedAuthRequest(r), conn: conn, ctx: ctx, cancel: cancel, nodes: map[string]bool{}, notices: make(chan fileEvent, 64), writes: make(map[uploadKey]context.CancelFunc)}
	owner.writer = writer
	s.mu.Lock()
	if s.closed || ctx.Err() != nil || !s.sessions[sessionID].After(time.Now()) {
		s.mu.Unlock()
		return
	}
	s.filesMu.Lock()
	s.fileOwners[owner.id] = owner
	s.filesMu.Unlock()
	s.mu.Unlock()
	defer s.endFileOwner(owner)
	defer s.unsubscribeUpdate(owner, updateScope{})
	stop := context.AfterFunc(ctx, func() { conn.CloseNow() })
	defer stop()
	go writer.run(cancel)
	if err := s.fileEvent(owner, fileEvent{Type: "session", ID: owner.id}); err != nil {
		return
	}
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case event := <-owner.notices:
				if err := s.fileEvent(owner, event); err != nil {
					cancel()
					return
				}
			case <-ticker.C:
				ping, done := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(ping)
				done()
				if err != nil {
					conn.CloseNow()
					return
				}
			}
		}
	}()
	streams := webStreams{active: make(map[uint32]*webStream)}
	calls := make(chan rpcRequest, 64)
	callsDone := make(chan struct{})
	defer func() { cancel(); streams.workers.Wait(); <-callsDone }()
	go func() {
		defer close(callsDone)
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case request := <-calls:
				result, err := s.webOperation(ctx, owner, request)
				chinese := lang.Load()
				if sendResult(request.ID, webResult(chinese, result), err, func(reply rpcReply) error {
					if reply.Failure != nil {
						failure := *reply.Failure
						failure.Message = webtext.Message(chinese, failure.Code, failure.Message)
						reply.Failure = &failure
					}
					return writer.json(ctx, reply)
				}) != nil {
					cancel()
				}
			}
		}
	}()
	for {
		var m struct {
			updateRequest
			rpcRequest
			Language string          `json:"language"`
			Stream   uint32          `json:"stream"`
			Frame    json.RawMessage `json:"frame"`
		}
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageBinary {
			if len(data) <= 4 || len(data) > 4+browserFileChunk {
				conn.Close(websocket.StatusPolicyViolation, "invalid binary stream frame")
				return
			}
			streams.route(binary.BigEndian.Uint32(data), kind, data[4:], false)
			continue
		}
		if json.Unmarshal(data, &m) != nil {
			conn.Close(websocket.StatusPolicyViolation, "invalid workspace frame")
			return
		}
		switch {
		case m.Type == "request" && m.ID != "" && len(m.ID) <= 128:
			select {
			case calls <- m.rpcRequest:
			default:
				conn.Close(websocket.StatusPolicyViolation, "too many pending requests")
				return
			}
		case m.Type == "file.open" || m.Type == "terminal.open":
			if err := streams.open(s, owner, webStreamFrame{Type: m.Type, Stream: m.Stream, Frame: m.Frame}); err != nil {
				conn.Close(websocket.StatusPolicyViolation, "invalid stream open")
				return
			}
		case m.Type == "stream" && m.Stream != 0 && len(m.Frame) != 0:
			data := []byte(m.Frame)
			if string(data) == `"ack"` {
				data = []byte("ack")
			}
			streams.route(m.Stream, websocket.MessageText, data, false)
		case m.Type == "stream.cancel" && m.Stream != 0:
			streams.route(m.Stream, 0, nil, true)
		case m.Type == "language":
			lang.Store(m.Language == "zh")
		case m.Type == "ping":
		case m.Type == "subscribe" && s.validUpdateScope(m.updateScope):
			s.subscribeUpdate(owner, m.updateScope)
		case m.Type == "unsubscribe" && s.validUpdateScope(m.updateScope):
			s.unsubscribeUpdate(owner, m.updateScope)
		default:
			conn.Close(websocket.StatusPolicyViolation, "invalid file session message")
			return
		}
	}
}
func (s *Server) fileEvent(owner *fileOwner, event fileEvent) error {
	chinese := webChinese(owner.ctx)
	if event.Download != nil {
		download := webResult(chinese, *event.Download).(download)
		event.Download = &download
	}
	event.Error = webtext.Message(chinese, "node_unavailable", event.Error)
	return owner.writer.json(owner.ctx, event)
}
func (s *Server) endFileOwner(owner *fileOwner) {
	owner.cancel()
	s.filesMu.Lock()
	delete(s.fileOwners, owner.id)
	nodes := make([]string, 0, len(owner.nodes))
	for node := range owner.nodes {
		nodes = append(nodes, node)
	}
	for id, t := range s.downloads {
		if t.owner == owner {
			t.cancel()
			t.stopPeer()
			delete(s.downloads, id)
		}
	}
	s.filesMu.Unlock()
	for _, node := range nodes {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		reply, body, err := s.callFile(ctx, node, nil, files.Request{Op: "owner.cancel", Owner: owner.id}, nil)
		if err != nil {
			s.mu.Lock()
			online := s.peers[node] != nil
			s.mu.Unlock()
			if online {
				log.Printf("cancel file owner on node %s: %v", node, err)
			}
		}
		if err == nil {
			if reply.Failure != nil {
				log.Printf("cancel file owner on node %s: %s", node, reply.Failure.Message)
			}
			body.Close()
		}
		cancel()
		s.mu.Lock()
		if p := s.peers[node]; p != nil {
			for id, uploadOwner := range p.uploadOwners {
				if uploadOwner == owner.id {
					delete(p.uploadOwners, id)
				}
			}
			s.deliverAgentRelease(node, p)
		}
		s.mu.Unlock()
	}
}
func (s *Server) stopFileSessions(session string) {
	s.filesMu.Lock()
	var list []*fileOwner
	for _, o := range s.fileOwners {
		if session == "" || o.session == session {
			list = append(list, o)
		}
	}
	s.filesMu.Unlock()
	for _, o := range list {
		o.cancel()
		o.conn.CloseNow()
	}
}
func (s *Server) removeNodeFileTasks(nodeID string) {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	for id, t := range s.downloads {
		if t.data.NodeID == nodeID {
			t.cancel()
			t.stopPeer()
			delete(s.downloads, id)
		}
	}
}
func (s *Server) requestFileOwner(w http.ResponseWriter, r *http.Request) *fileOwner {
	id := r.Header.Get("X-Probex-File-Session")
	if id == "" {
		id = r.URL.Query().Get("file_session")
	}
	s.filesMu.Lock()
	o := s.fileOwners[id]
	s.filesMu.Unlock()
	if o == nil || o.ctx.Err() != nil {
		fileProblem(w, r, 410, "cancelled", "file session is missing or ended")
		return nil
	}
	session, _ := r.Context().Value(sessionKey{}).(string)
	if o.session != session {
		fileProblem(w, r, 403, "unauthorized", "file session belongs to another login")
		return nil
	}
	return o
}

func fileAttachment(w http.ResponseWriter, path string) {
	filename := pathpkg.Base(strings.ReplaceAll(path, "\\", "/"))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
}

func (s *Server) servePreview(w http.ResponseWriter, r *http.Request) {
	owner := s.requestFileOwner(w, r)
	if owner == nil {
		return
	}
	path := r.URL.Query().Get("path")
	media := filePreviewType(path)
	if media == "" {
		fileProblem(w, r, 415, "unsupported", "file type has no media preview; download the file instead")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(owner.ctx, cancel)
	defer stop()
	stopIO := context.AfterFunc(ctx, func() { http.NewResponseController(w).SetWriteDeadline(time.Now()) })
	defer stopIO()
	s.serveNodeFile(ctx, w, r, r.PathValue("node"), owner.id, path, media)
}

func fileProblem(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeWebProblem(w, r, status, code, message)
}
