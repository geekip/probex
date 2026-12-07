package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"probex/internal/files"
	"probex/internal/protocol"
	"strings"
	"time"
)

const blobDownloadLimit int64 = 32 << 20

type download struct {
	Transport string `json:"transport"`
	ID        string `json:"id"`
	NodeID    string `json:"node_id"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
}
type downloadTask struct {
	data     download
	owner    *fileOwner
	peer     *peer
	ctx      context.Context
	cancel   context.CancelFunc
	stopPeer func() bool
	claimed  bool
	resume   chan struct{}
}

func (s *Server) downloadEvent(task *downloadTask) {
	s.filesMu.Lock()
	exists := s.downloads[task.data.ID] == task
	snapshot := task.data
	s.filesMu.Unlock()
	if exists {
		if err := s.fileEvent(task.owner, fileEvent{Type: "download", NodeID: snapshot.NodeID, Download: &snapshot}); err != nil {
			task.owner.conn.CloseNow()
		}
	}
}
func (s *Server) failDownload(task *downloadTask, err error) {
	s.filesMu.Lock()
	if s.downloads[task.data.ID] != task || task.data.State == "completed" || task.data.State == "failed" {
		s.filesMu.Unlock()
		return
	}
	task.data.State, task.data.Error = "failed", err.Error()
	s.filesMu.Unlock()
	task.stopPeer()
	s.downloadEvent(task)
}
func (s *Server) grantDownload(ctx context.Context, owner *fileOwner, nodeID, path string) (download, error) {
	p, finish, err := s.beginFileTask(nodeID, nil)
	if err != nil {
		return download{}, err
	}
	defer finish()
	meta, body, err := s.callFile(ctx, nodeID, p, files.Request{Op: "read.info", Path: path, Owner: owner.id}, nil)
	if err != nil {
		return download{}, operationError(502, "node_unavailable", err.Error())
	}
	body.Close()
	if f := meta.Failure; f != nil {
		return download{}, operationError(f.HTTPStatus(), f.Code, f.Message)
	}
	mode := "websocket"
	if meta.Size > blobDownloadLimit {
		mode = "http"
	}
	taskCtx, taskCancel := context.WithCancel(owner.ctx)
	snapshot := download{ID: protocol.RandomID(), NodeID: nodeID, Path: path, Size: meta.Size, State: "queued", Transport: mode}
	task := &downloadTask{data: snapshot, owner: owner, peer: p, ctx: taskCtx, cancel: taskCancel}
	s.filesMu.Lock()
	if owner.ctx.Err() != nil {
		s.filesMu.Unlock()
		taskCancel()
		return download{}, operationError(410, "cancelled", "file session ended")
	}
	owner.nodes[nodeID] = true
	s.downloads[snapshot.ID] = task
	task.stopPeer = context.AfterFunc(p.ctx, func() {
		s.failDownload(task, errors.New("node disconnected"))
		task.cancel()
	})
	s.filesMu.Unlock()
	return snapshot, nil
}

func (s *Server) webOperation(ctx context.Context, owner *fileOwner, req rpcRequest) (any, error) {
	switch req.Method {
	case "security.get", "security.password.update", "security.2fa.setup", "security.2fa.enable", "security.2fa.disable":
		return s.securityOperation(owner, req)
	case "downloads.create":
		var params struct {
			Path string `json:"path"`
		}
		if err := req.decode(&params); err != nil {
			return nil, err
		}
		if params.Path == "" {
			return nil, operationError(400, "invalid_path", "path required")
		}
		return s.grantDownload(ctx, owner, req.Node, params.Path)
	case "downloads.pause", "downloads.resume", "downloads.status", "downloads.cancel":
		return s.controlDownload(owner, req.Target, strings.TrimPrefix(req.Method, "downloads."))
	default:
		return s.operation(req)
	}
}

func (s *Server) controlDownload(owner *fileOwner, id, action string) (download, error) {
	s.filesMu.Lock()
	task := s.downloads[id]
	if task == nil || task.owner != owner {
		s.filesMu.Unlock()
		return download{}, operationError(404, "not_found", "download not found for this file session")
	}
	if action == "status" {
		snap := task.data
		s.filesMu.Unlock()
		return snap, nil
	}
	if action == "cancel" {
		delete(s.downloads, id)
		snap := task.data
		s.filesMu.Unlock()
		task.cancel()
		task.stopPeer()
		return snap, nil
	}
	if task.data.State == "failed" || task.data.State == "completed" || task.ctx.Err() != nil {
		s.filesMu.Unlock()
		return download{}, operationError(409, "transfer_ended", "download ended; create a new download")
	}
	if action == "pause" && task.resume == nil {
		task.resume = make(chan struct{})
		task.data.State = "paused"
	}
	if action == "resume" && task.resume != nil {
		close(task.resume)
		task.resume = nil
		task.data.State = "queued"
		if task.claimed {
			task.data.State = "downloading"
		}
	}
	snap := task.data
	s.filesMu.Unlock()
	s.downloadEvent(task)
	return snap, nil
}

// A small download grant is consumed exactly once by the page that requested it.
func (s *Server) openBlobDownload(ctx context.Context, owner *fileOwner, node, id string) (files.Reply, io.ReadCloser, error) {
	s.filesMu.Lock()
	task := s.downloads[id]
	if task == nil || task.owner != owner || task.data.NodeID != node || task.data.Transport != "websocket" {
		s.filesMu.Unlock()
		return files.Reply{}, nil, operationError(404, "not_found", "download grant not found")
	}
	delete(s.downloads, id)
	snap := task.data
	s.filesMu.Unlock()
	task.stopPeer()
	task.cancel()
	if snap.State == "failed" {
		return files.Reply{}, nil, operationError(409, "node_offline", "node disconnected")
	}
	reply, body, err := s.callFile(ctx, node, task.peer, files.Request{Op: "read", Path: snap.Path, Owner: owner.id}, nil)
	if err != nil {
		return files.Reply{}, nil, operationError(502, "node_unavailable", err.Error())
	}
	if reply.Failure == nil && (reply.Size != snap.Size || reply.Length != snap.Size) {
		body.Close()
		return files.Reply{}, nil, operationError(409, "file_changed", "file size changed; create a new download")
	}
	return reply, body, nil
}
func (s *Server) downloadAPI(w http.ResponseWriter, r *http.Request, path string) {
	owner := s.requestFileOwner(w, r)
	if owner == nil {
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		fileProblem(w, r, 405, "invalid_request", "method not allowed")
		return
	}
	s.filesMu.Lock()
	task := s.downloads[path]
	if task == nil || task.owner != owner || task.data.Transport != "http" {
		s.filesMu.Unlock()
		fileProblem(w, r, 404, "not_found", "attachment not found for this file session")
		return
	}
	snapshot := task.data
	if r.Method == "HEAD" || r.Header.Get("Range") != "" {
		s.filesMu.Unlock()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(task.ctx, cancel)
		defer stop()
		s.serveDownloadRange(ctx, w, r, task, snapshot)
		return
	}
	if task.data.State == "failed" || task.data.State == "completed" || task.ctx.Err() != nil {
		s.filesMu.Unlock()
		fileProblem(w, r, 409, "transfer_ended", "download ended; create a new download")
		return
	}
	if task.claimed {
		s.filesMu.Unlock()
		fileProblem(w, r, 409, "transfer_ended", "download response cannot be reopened or resumed; create a new download")
		return
	}
	task.claimed = true
	if task.resume == nil {
		task.data.State = "downloading"
	}
	s.filesMu.Unlock()
	s.serveDownload(w, r, task)
}
func (s *Server) serveDownloadRange(ctx context.Context, w http.ResponseWriter, r *http.Request, task *downloadTask, snap download) {
	p, finish, err := s.beginFileTask(snap.NodeID, task.peer)
	if err != nil {
		fileProblem(w, r, 502, "node_unavailable", err.Error())
		return
	}
	defer finish()
	req := files.Request{Op: "read.info", Path: snap.Path, Owner: task.owner.id}
	reply, body, err := s.callFile(ctx, snap.NodeID, p, req, nil)
	if err != nil {
		fileProblem(w, r, 502, "node_unavailable", err.Error())
		return
	}
	body.Close()
	if f := reply.Failure; f != nil {
		writeHTTPFileFailure(w, r, *f)
		return
	}
	if reply.Size != snap.Size || reply.Modified == nil {
		fileProblem(w, r, 409, "file_changed", "file changed before download")
		return
	}
	fileAttachment(w, snap.Path)
	f := &remoteFile{ctx: ctx, server: s, peer: p, node: snap.NodeID, request: req, size: snap.Size}
	defer f.close()
	http.ServeContent(w, r, snap.Path, *reply.Modified, f)
}

func (s *Server) waitDownload(ctx context.Context, task *downloadTask) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.filesMu.Lock()
		resume := task.resume
		s.filesMu.Unlock()
		if resume == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resume:
		}
	}
}
func (s *Server) serveDownload(w http.ResponseWriter, r *http.Request, task *downloadTask) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(task.ctx, cancel)
	defer stop()
	controller := http.NewResponseController(w)
	stopIO := context.AfterFunc(ctx, func() {
		if err := controller.SetWriteDeadline(time.Now()); err != nil {
			log.Printf("cancel download response: %v", err)
		}
	})
	defer stopIO()
	s.filesMu.Lock()
	snapshot := task.data
	s.filesMu.Unlock()
	p, finish, err := s.beginFileTask(snapshot.NodeID, task.peer)
	if err != nil {
		s.failDownload(task, err)
		fileProblem(w, r, 502, "node_unavailable", err.Error())
		return
	}
	defer finish()
	reply, body, err := s.callFile(ctx, snapshot.NodeID, p, files.Request{Op: "read", Path: snapshot.Path, Owner: task.owner.id}, nil)
	if err != nil {
		s.failDownload(task, err)
		fileProblem(w, r, 502, "node_unavailable", err.Error())
		return
	}
	defer body.Close()
	if f := reply.Failure; f != nil {
		s.failDownload(task, errors.New(f.Message))
		writeHTTPFileFailure(w, r, *f)
		return
	}
	if reply.Size != snapshot.Size || reply.Length != snapshot.Size {
		err = errors.New("file length changed before download; create a new download")
		s.failDownload(task, err)
		fileProblem(w, r, 409, "file_changed", err.Error())
		return
	}
	fileAttachment(w, snapshot.Path)
	w.Header().Set("Content-Length", fmt.Sprint(snapshot.Size))
	w.WriteHeader(200)
	if err := controller.Flush(); err != nil {
		s.failDownload(task, err)
		return
	}
	s.downloadEvent(task)
	lastEvent := time.Now()
	data := make([]byte, 32<<10)
	for {
		if err = s.waitDownload(ctx, task); err != nil {
			break
		}
		n, readErr := body.Read(data)
		if n > 0 {
			if err = s.waitDownload(ctx, task); err != nil {
				break
			}
			var written int
			written, err = w.Write(data[:n])
			s.filesMu.Lock()
			task.data.Offset += int64(written)
			finished := task.data.Offset == task.data.Size
			s.filesMu.Unlock()
			if err == nil {
				err = controller.Flush()
			}
			if err != nil {
				break
			}
			if finished {
				break
			}
			if time.Since(lastEvent) >= 200*time.Millisecond {
				s.downloadEvent(task)
				lastEvent = time.Now()
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				err = readErr
			}
			break
		}
	}
	if err != nil {
		s.failDownload(task, err)
		return
	}
	s.filesMu.Lock()
	if task.data.Offset != task.data.Size {
		s.filesMu.Unlock()
		s.failDownload(task, io.ErrUnexpectedEOF)
		return
	}
	if s.downloads[task.data.ID] == task && task.ctx.Err() == nil {
		task.data.State = "completed"
	}
	s.filesMu.Unlock()
	task.stopPeer()
	s.downloadEvent(task)
}
