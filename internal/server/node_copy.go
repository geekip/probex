package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"path"
	"strings"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"
)

// A copy keeps each endpoint bound to the Agent session that started it.
type copyEndpoint struct {
	server *Server
	node   string
	peer   *peer
	owner  string
}

func (e copyEndpoint) call(ctx context.Context, req files.Request, input io.Reader, metadata any) (files.Reply, error) {
	req.Owner = e.owner
	reply, body, err := e.server.callFile(ctx, e.node, e.peer, req, input)
	if err != nil {
		return reply, err
	}
	defer body.Close()
	if reply.Failure != nil {
		return reply, reply.Failure
	}
	if metadata != nil {
		err = json.NewDecoder(io.LimitReader(body, protocol.MaxMessage)).Decode(metadata)
	}
	return reply, err
}

func (s *Server) copyNodeFile(ctx context.Context, to string, destPeer *peer, req files.Request, exactName string, overwrite bool) (files.Reply, error) {
	if !s.nodeEnabled(req.SourceNode) || req.SourceNode == to || req.Path == "" || req.Destination == "" {
		return files.Reply{}, operationError(400, "invalid_request", "select a source file and a directory on another node")
	}
	sourcePeer, finish, err := s.beginFileTask(req.SourceNode, nil)
	if err != nil {
		return files.Reply{}, err
	}
	defer finish()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(sourcePeer.ctx, cancel)
	defer stop()
	source := copyEndpoint{s, req.SourceNode, sourcePeer, req.Owner}
	dest := copyEndpoint{s, to, destPeer, req.Owner}
	var entry, directory files.Entry
	if _, err := source.call(ctx, files.Request{Op: "stat", Path: req.Path}, nil, &entry); err != nil {
		return files.Reply{}, err
	}
	if entry.Type != "file" && entry.Type != "directory" || entry.LinkKind == "shortcut" || entry.LinkKind == "symlink" {
		return files.Reply{}, operationError(415, "unsupported", "only regular files and directories can be copied between nodes")
	}
	if _, err := dest.call(ctx, files.Request{Op: "stat", Path: req.Destination}, nil, &directory); err != nil {
		return files.Reply{}, err
	}
	if directory.Type != "directory" || exactName == "" && directory.Path != req.Destination || entry.Path != req.Path {
		return files.Reply{}, operationError(400, "invalid_request", "select an absolute file path and destination directory")
	}
	target, err := s.store.node(to)
	if err != nil {
		return files.Reply{}, err
	}
	windows := target.Info.OS == "windows"
	name := exactName
	if name == "" {
		name = entry.Name
	}
	if !validCopyFilename(name, windows) {
		return files.Reply{}, operationError(400, "invalid_request", "invalid destination filename")
	}
	if exactName == "" {
		req.ID = "" // Web copies always allocate their own destination.
	} else if req.ID != "" && (entry.Type != "file" || !overwrite) {
		return files.Reply{}, operationError(400, "invalid_request", "reserved uploads require a regular-file overwrite")
	}
	if entry.Type == "directory" {
		if exactName != "" && !req.Recursive {
			return files.Reply{}, operationError(400, "invalid_request", "directory copy requires -r")
		}
		return source.copyDirectory(ctx, dest, entry, remoteCopyPath(directory.Path, name, windows), windows, exactName == "")
	}
	if exactName == "" {
		var available struct{ Path string }
		if _, err := dest.call(ctx, files.Request{Op: "name.available", Path: remoteCopyPath(directory.Path, name, windows)}, nil, &available); err != nil {
			return files.Reply{}, err
		}
		name = path.Base(available.Path)
		if windows {
			name = path.Base(strings.ReplaceAll(available.Path, "\\", "/"))
		}
		if !validCopyFilename(name, windows) || remoteCopyPath(directory.Path, name, windows) != available.Path {
			return files.Reply{}, operationError(400, "invalid_request", "invalid destination filename")
		}
	}
	return source.copyRegular(ctx, dest, entry, remoteCopyPath(directory.Path, name, windows), overwrite, req.ID)
}

func copyFileChanged(e files.Entry, read files.Reply) bool {
	return e.Type != "file" || e.LinkKind == "shortcut" || e.Size == nil || *e.Size != read.Length ||
		e.Modified == nil || read.Modified == nil || !e.Modified.Equal(*read.Modified)
}

func (source copyEndpoint) copyRegular(ctx context.Context, dest copyEndpoint, entry files.Entry, target string, overwrite bool, reservedID string) (result files.Reply, err error) {
	read, data, err := source.openRegular(ctx, entry)
	if err != nil {
		return files.Reply{}, err
	}
	defer data.Close()
	if reservedID != "" {
		status, err := dest.call(ctx, files.Request{Op: "upload.status", ID: reservedID}, nil, nil)
		if err != nil {
			return files.Reply{}, err
		}
		u := status.Upload
		if u == nil || u.ID != reservedID || u.State != "uploading" || u.Offset != 0 || u.Size != read.Length || u.Path != target {
			return files.Reply{}, operationError(409, "invalid_state", "reserved upload does not match the copy")
		}
		if err := source.writeRegular(ctx, dest, entry, read, data, reservedID); err != nil {
			return files.Reply{}, err
		}
		prepared, err := dest.call(ctx, files.Request{Op: "upload.prepare", ID: reservedID}, nil, nil)
		if f := prepared.Failure; f != nil && f.Code == "invalid_request" && f.Message == "unknown file operation" {
			return files.Reply{}, operationError(415, "unsupported", "update the destination Agent to merge directories between nodes")
		}
		if err == nil && (prepared.Upload == nil || prepared.Upload.State != "prepared") {
			return files.Reply{}, errors.New("destination did not confirm the staged copy")
		}
		return files.Reply{Path: u.Path, Size: u.Size}, err
	}
	id := protocol.RandomID()
	upload := files.UploadRequest{ID: id, Path: target, Size: read.Length, Overwrite: overwrite}
	if err := ctx.Err(); err != nil {
		return files.Reply{}, err
	}
	// The upload ID is private to this relay. Discard its status after
	// commit, or cancel its temporary file if the copy did not finish.
	defer func() {
		if dest.peer.ctx.Err() != nil {
			return
		}
		cleanup, end := context.WithTimeout(dest.peer.ctx, 5*time.Second)
		defer end()
		_, cleanupErr := dest.call(cleanup, files.Request{Op: "upload.cancel", ID: id}, nil, nil)
		var failure *files.Failure
		if cleanupErr == nil || errors.As(cleanupErr, &failure) && failure.Code == "not_found" {
			return
		}
		if err == nil {
			log.Printf("release completed copy upload on node %s: %v", dest.node, cleanupErr)
			return
		}
		err = errors.Join(err, cleanupErr)
	}()
	// Await the metadata acknowledgement before sending cancel, otherwise the
	// cancellation can arrive while the Agent is still creating this upload.
	begin, finishBegin := context.WithTimeout(dest.peer.ctx, 10*time.Second)
	_, err = dest.call(begin, files.Request{Op: "upload.begin", Upload: &upload}, nil, nil)
	finishBegin()
	if err != nil {
		return files.Reply{}, err
	}
	if err := source.writeRegular(ctx, dest, entry, read, data, id); err != nil {
		return files.Reply{}, err
	}
	done, err := dest.call(ctx, files.Request{Op: "upload.commit", ID: id}, nil, nil)
	if err != nil {
		return files.Reply{}, err
	}
	if done.Upload == nil || done.Upload.State != "completed" {
		return files.Reply{}, errors.New("destination did not confirm the copy")
	}
	return files.Reply{Path: done.Upload.Path, Size: read.Length}, nil
}

func (source copyEndpoint) writeRegular(ctx context.Context, dest copyEndpoint, entry files.Entry, read files.Reply, data io.Reader, id string) error {
	for offset := int64(0); offset < read.Length; {
		length := min(read.Length-offset, int64(files.UploadChunk))
		r, err := dest.call(ctx, files.Request{Op: "upload.write", ID: id, Offset: offset, Length: length}, data, nil)
		if err != nil {
			return err
		}
		offset += length
		if r.Upload == nil || r.Upload.Offset != offset {
			return errors.New("destination did not acknowledge the copied bytes")
		}
	}
	return source.checkCopiedFile(ctx, entry.Path, read)
}

func (e copyEndpoint) openRegular(ctx context.Context, entry files.Entry) (files.Reply, io.ReadCloser, error) {
	req := files.Request{Op: "read", Path: entry.Path, Owner: e.owner}
	read, data, err := e.server.callFile(ctx, e.node, e.peer, req, nil)
	if err != nil {
		return read, nil, err
	}
	if read.Failure != nil {
		data.Close()
		return read, nil, read.Failure
	}
	if copyFileChanged(entry, read) {
		data.Close()
		return read, nil, operationError(409, "file_changed", "source file changed during copy")
	}
	return read, data, nil
}

func (e copyEndpoint) checkCopiedFile(ctx context.Context, path string, read files.Reply) error {
	var entry files.Entry
	if _, err := e.call(ctx, files.Request{Op: "stat", Path: path}, nil, &entry); err != nil {
		return err
	}
	if copyFileChanged(entry, read) {
		return operationError(409, "file_changed", "source file changed during copy")
	}
	return nil
}
