package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"

	"probex/internal/files"
	"probex/internal/protocol"
)

func (source copyEndpoint) copyDirectory(ctx context.Context, dest copyEndpoint, entry files.Entry, target string, windows, keepBoth bool) (files.Reply, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := dest.server.openPeerStream(ctx, dest.node, protocol.Message{Purpose: "file"}, dest.peer)
	if err != nil {
		return files.Reply{}, err
	}
	defer stream.Close()
	if err := protocol.WriteFrameJSON(stream, files.Request{Op: "directory.receive", Path: target, Owner: dest.owner, KeepBoth: keepBoth}); err != nil {
		return files.Reply{}, err
	}
	var ready files.Reply
	if err := protocol.ReadFrameJSON(stream, &ready); err != nil {
		return files.Reply{}, err
	}
	if ready.Failure != nil {
		if ready.Failure.Code == "invalid_request" && ready.Failure.Message == "unknown file operation" {
			return files.Reply{}, operationError(415, "unsupported", "update the destination Agent to copy directories between nodes")
		}
		return files.Reply{}, ready.Failure
	}
	if !validCopyFilename(ready.Path, windows) {
		return files.Reply{}, errors.New("invalid directory copy staging name")
	}

	// Read the destination response concurrently: it can reject a filename or
	// run out of space while a large source file is still being transmitted.
	sent := make(chan error, 1)
	go func() {
		err := source.writeDirectory(ctx, entry, ready.Path, windows, stream)
		if err != nil {
			stream.Close()
		}
		sent <- err
	}()
	var done files.Reply
	readErr := protocol.ReadFrameJSON(stream, &done)
	cancel()
	sendErr := <-sent
	if done.Failure != nil {
		return files.Reply{}, done.Failure
	}
	if err := errors.Join(sendErr, readErr); err != nil {
		return files.Reply{}, err
	}
	dest.server.publishFiles(dest.node, dest.owner, []fileChange{{Kind: "upsert", Path: done.Path}})
	return done, nil
}

// Read the complete listing before opening its children's streams. This keeps
// an idle directory listing off the network while a large child is copied.
func (e copyEndpoint) listForCopy(ctx context.Context, directory string) ([]files.Entry, error) {
	var before files.Entry
	if _, err := e.call(ctx, files.Request{Op: "stat", Path: directory}, nil, &before); err != nil {
		return nil, err
	}
	if before.Type != "directory" {
		return nil, operationError(409, "file_changed", "source directory changed during copy")
	}
	req := files.Request{Op: "list", Path: directory, Owner: e.owner}
	reply, listing, err := e.server.callFile(ctx, e.node, e.peer, req, nil)
	if err != nil {
		return nil, err
	}
	defer listing.Close()
	if reply.Failure != nil {
		return nil, reply.Failure
	}
	var entries []files.Entry
	decoder := json.NewDecoder(listing)
	for {
		var child files.Entry
		if err := decoder.Decode(&child); err != nil {
			if err != io.EOF {
				return nil, err
			}
			break
		}
		entries = append(entries, child)
	}
	return entries, nil
}

func (source copyEndpoint) writeDirectory(ctx context.Context, root files.Entry, staging string, windows bool, stream io.Writer) error {
	type directory struct{ source, relative string }
	pending := []directory{{source: root.Path}}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := source.listForCopy(ctx, dir.source)
		if err != nil {
			return err
		}
		for _, child := range entries {
			// Two different nodes can be looking at the same physical disk.
			if child.Name == staging && child.Type == "directory" {
				continue
			}
			if !validCopyFilename(child.Name, windows) {
				return operationError(400, "invalid_request", "invalid destination filename")
			}
			relative := path.Join(dir.relative, child.Name)
			switch {
			case child.Type == "directory":
				if err := protocol.WriteFrameJSON(stream, files.Request{Op: "mkdir", Path: relative}); err != nil {
					return err
				}
				pending = append(pending, directory{child.Path, relative})
			case child.Type == "file" && child.LinkKind != "shortcut" && child.LinkKind != "symlink":
				if err := source.writeTreeFile(ctx, child, relative, stream); err != nil {
					return err
				}
			default:
				return &files.Failure{Code: "unsupported", Message: "cannot copy links or special files between nodes: " + child.Path, Reason: "unsupported_copy_entry", Args: []string{child.Path}}
			}
		}
	}
	return protocol.WriteFrameJSON(stream, files.Request{Op: "commit"})
}

func (source copyEndpoint) writeTreeFile(ctx context.Context, entry files.Entry, relative string, stream io.Writer) error {
	read, data, err := source.openRegular(ctx, entry)
	if err != nil {
		return err
	}
	defer data.Close()
	if err := protocol.WriteFrameJSON(stream, files.Request{Op: "file", Path: relative, Length: read.Length}); err != nil {
		return err
	}
	if _, err := io.CopyN(stream, data, read.Length); err != nil {
		return err
	}
	return source.checkCopiedFile(ctx, entry.Path, read)
}
