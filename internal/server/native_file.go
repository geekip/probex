package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"probex/internal/files"
	"probex/internal/protocol"
)

// callFile uses a ticketed stream for a single request; its caller owns the
// returned response body even for an operation-level error.
func (s *Server) callFile(ctx context.Context, node string, req files.Request, body io.Reader) (files.Reply, io.ReadCloser, error) {
	var reply files.Reply
	stream, err := s.openStream(ctx, node, protocol.Message{Purpose: "file"})
	if err != nil {
		return reply, nil, err
	}
	err = protocol.WriteFrameJSON(stream, req)
	if err == nil && (req.Op == "upload.write" || req.Op == "text.save" || req.Op == "text.create" || req.Op == "batch") && req.Length > 0 {
		_, err = io.CopyN(stream, body, req.Length)
	}
	if err == nil {
		err = protocol.ReadFrameJSON(stream, &reply)
	}
	if err != nil {
		stream.Close()
		return reply, nil, err
	}
	if reply.Failure == nil || req.Op == "permissions.set" && reply.Path != "" {
		s.recordFileMutation(node, req, reply)
	}
	return reply, stream, nil
}

// remoteFile opens a new bounded data stream when ServeContent seeks, for
// example when satisfying a multipart Range. Its size query is metadata-only.
type remoteFile struct {
	ctx          context.Context
	server       *Server
	node         string
	request      files.Request
	offset, size int64
	current      io.ReadCloser
}

func (f *remoteFile) close() {
	if f.current != nil {
		f.current.Close()
		f.current = nil
	}
}
func (f *remoteFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.offset
	case io.SeekEnd:
		offset += f.size
	default:
		return 0, errors.New("invalid seek origin")
	}
	if offset < 0 {
		return 0, errors.New("negative file offset")
	}
	if offset != f.offset {
		f.close()
		f.offset = offset
	}
	return offset, nil
}
func (f *remoteFile) Read(p []byte) (int, error) {
	if f.offset >= f.size {
		return 0, io.EOF
	}
	if f.current == nil {
		f.request.Op, f.request.Offset = "read", f.offset
		reply, body, err := f.server.callFile(f.ctx, f.node, f.request, nil)
		if err != nil {
			return 0, err
		}
		if reply.Failure != nil {
			body.Close()
			return 0, reply.Failure
		}
		if reply.Size != f.size {
			body.Close()
			return 0, errors.New("file size changed while reading")
		}
		f.current = body
	}
	n, err := f.current.Read(p)
	f.offset += int64(n)
	return n, err
}
func (s *Server) serveNodeFile(ctx context.Context, w http.ResponseWriter, r *http.Request, node, owner, path, preview string) {
	req := files.Request{Op: "read.info", Path: path, Owner: owner}
	reply, body, err := s.callFile(ctx, node, req, nil)
	if err != nil {
		fileProblem(w, r, 502, "node_unavailable", err.Error())
		return
	}
	body.Close()
	if f := reply.Failure; f != nil {
		writeHTTPFileFailure(w, r, *f)
		return
	}
	if reply.Modified == nil {
		fileProblem(w, r, 502, "invalid_response", fmt.Sprintf("missing modification time for %s", path))
		return
	}
	fileAttachment(w, path)
	if preview != "" {
		w.Header().Set("Content-Type", preview)
		w.Header().Set("Content-Disposition", "inline")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'; font-src data:")
	}
	file := &remoteFile{ctx: ctx, server: s, node: node, request: req, size: reply.Size}
	defer file.close()
	http.ServeContent(w, r, path, *reply.Modified, file)
}
