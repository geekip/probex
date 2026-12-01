package server

import (
	"bytes"
	"encoding/json"

	"probex/internal/files"
)

type fileChange struct {
	Kind        string `json:"kind"`
	Path        string `json:"path,omitempty"`
	Destination string `json:"destination,omitempty"`
	Recursive   bool   `json:"recursive,omitempty"`
}

func (s *Server) publishFiles(node, source string, changes []fileChange) {
	if len(changes) == 0 {
		return
	}
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	for owner, scopes := range s.updates.owners {
		if scopes[updateScope{Topic: "files"}] {
			queueUpdate(owner, fileEvent{Type: "change", Topic: "files", NodeID: node, Changes: changes, Self: source == owner.id})
		}
	}
}

func mutationChange(op, path, destination string) fileChange {
	switch op {
	case "rename":
		return fileChange{Kind: "rename", Path: path, Destination: destination}
	case "remove":
		return fileChange{Kind: "remove", Path: path}
	case "copy":
		return fileChange{Kind: "upsert", Path: destination}
	}
	return fileChange{Kind: "upsert", Path: path}
}

func (s *Server) recordFileMutation(node string, req files.Request, reply files.Reply) {
	var changes []fileChange
	switch req.Op {
	case "create", "mkdir", "rename", "remove":
		changes = append(changes, mutationChange(req.Op, req.Path, req.Destination))
	case "copy":
		changes = append(changes, mutationChange(req.Op, req.Path, reply.Path))
	case "permissions.set":
		if reply.Path != "" {
			changes = append(changes, fileChange{Kind: "permissions", Path: reply.Path, Recursive: req.Recursive})
		}
	case "link.create", "link.edit":
		if req.Destination != "" && req.Destination != req.Path {
			changes = append(changes, mutationChange("rename", req.Path, req.Destination))
		} else {
			changes = append(changes, mutationChange("create", req.Path, ""))
		}
		if req.Hard && req.Target != "" {
			changes = append(changes, mutationChange("create", req.Target, ""))
		}
	case "upload.commit":
		if reply.Upload != nil && reply.Upload.State == "completed" {
			changes = append(changes, mutationChange("create", reply.Upload.Path, ""))
		}
	case "text.save":
		if reply.Text != nil {
			changes = append(changes, fileChange{Kind: "content", Path: reply.Text.Path})
		}
	case "text.create":
		if reply.Text != nil {
			changes = append(changes, mutationChange("create", reply.Text.Path, ""))
		}
	}
	s.publishFiles(node, req.Owner, changes)
}

// Observe acknowledged per-item mutations without buffering or altering the
// streamed batch response. A later failed item does not undo earlier results.
type batchChanges struct {
	server *Server
	node   string
	req    files.Request
	tail   []byte
}

func (b *batchChanges) observe(data []byte) {
	b.tail = append(b.tail, data...)
	var changes []fileChange
	for {
		end := bytes.IndexByte(b.tail, '\n')
		if end < 0 {
			break
		}
		var item files.BatchResult
		if json.Unmarshal(b.tail[:end], &item) == nil && item.Failure == nil {
			changes = append(changes, mutationChange(b.req.Action, item.Path, item.Destination))
		}
		b.tail = b.tail[end+1:]
	}
	b.server.publishFiles(b.node, b.req.Owner, changes)
}
