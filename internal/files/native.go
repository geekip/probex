package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"probex/internal/protocol"
)

// Request describes a filesystem operation. Writes carry Length raw bytes after the frame.
type Request struct {
	Text        *TextOptions `json:"text,omitempty"`
	Op          string       `json:"op"`
	SourceNode  string       `json:"source_node,omitempty"`
	Path        string       `json:"path,omitempty"`
	Destination string       `json:"destination,omitempty"`
	Target      string       `json:"target,omitempty"`
	Owner       string       `json:"owner,omitempty"`
	ID          string       `json:"id,omitempty"`
	Offset      int64        `json:"offset,omitempty"`
	Length      int64        `json:"length,omitempty"`
	Recursive   bool         `json:"recursive,omitempty"`
	KeepBoth    bool         `json:"keep_both,omitempty"`
	Hard        bool         `json:"hard,omitempty"`

	Initial     bool            `json:"initial,omitempty"`
	Resolve     bool            `json:"resolve,omitempty"`
	Action      string          `json:"action,omitempty"`
	Upload      *UploadRequest  `json:"upload,omitempty"`
	Permissions *PermissionEdit `json:"permissions,omitempty"`
}

type Failure struct {
	Code    string   `json:"code"`
	Message string   `json:"error"`
	Reason  string   `json:"reason,omitempty"`
	Args    []string `json:"args,omitempty"`
}

func (f *Failure) Error() string            { return f.Message }
func failure(code, message string) *Failure { return &Failure{Code: code, Message: message} }

func fileFailure(err error) *Failure {
	var f *Failure
	switch {
	case errors.As(err, &f):
		return f
	case errors.Is(err, os.ErrInvalid):
		return failure("invalid_request", err.Error())
	case errors.Is(err, os.ErrNotExist):
		return failure("not_found", err.Error())
	case errors.Is(err, os.ErrPermission):
		return failure("permission_denied", err.Error())
	case errors.Is(err, os.ErrExist):
		return failure("exists", err.Error())
	case spaceError(err):
		return failure("no_space", err.Error())
	default:
		return failure("io_error", err.Error())
	}
}

type Reply struct {
	Path     string     `json:"path,omitempty"`
	Text     *TextMeta  `json:"text,omitempty"`
	Failure  *Failure   `json:"failure,omitempty"`
	Size     int64      `json:"size,omitempty"`
	Length   int64      `json:"length"`
	Modified *time.Time `json:"modified,omitempty"`
	Upload   *Upload    `json:"upload,omitempty"`
}

type result struct {
	Reply
	data any
	file *os.File
}

func (s *Service) execute(ctx context.Context, req Request, body io.Reader) (out result, err error) {
	switch req.Op {
	case "text.save", "text.create":
		var meta TextMeta
		meta, err = s.saveText(ctx, req, body)
		out.Text = &meta
	case "name.available":
		var path string
		path, err = availableName(ctx, req.Path)
		out.data = map[string]string{"path": path}
	case "resolve":
		out.data, err = Resolve(req.Path)
	case "stat", "link.get":
		var p string
		p, err = absolute(req.Path)
		if err != nil {
			break
		}
		if req.Op == "link.get" {
			out.data, err = inspectLink(p)
			break
		}
		var info os.FileInfo
		info, err = os.Lstat(p)
		if err == nil {
			out.data = directoryEntry(p, info)
		}
	case "link.create", "link.edit":
		out.data, err = s.writeLink(req)
	case "permissions.get", "permissions.set":
		return s.permissionOperation(ctx, req)
	case "create", "mkdir", "rename", "copy", "remove":
		out.data, err = s.mutate(ctx, req)
		if err == nil && req.Op == "copy" {
			out.Path = out.data.(map[string]string)["path"]
		}
	case "read", "read.info":
		return openFile(req)
	case "owner.cancel":
		err = s.cancelOwner(req.Owner)
		out.data = map[string]bool{"ok": true}
	case "upload.begin":
		if req.Upload == nil {
			return out, failure("invalid_request", "upload details required")
		}
		var u Upload
		u, err = s.createUpload(req.Owner, *req.Upload)
		out.Upload = &u
	case "upload.write", "upload.status", "upload.prepare", "upload.commit", "upload.cancel":
		var u Upload
		u, err = s.uploadOp(ctx, req, body)
		out.Upload = &u
	default:
		err = failure("invalid_request", "unknown file operation")
	}
	return out, err
}

func openFile(req Request) (result, error) {
	var out result
	path, err := absolute(req.Path)
	if err != nil {
		return out, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() {
		return out, failure("unsupported", "only regular files can be read")
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	info, err = f.Stat()
	if err != nil {
		f.Close()
		return out, err
	}
	modified := info.ModTime()
	out.Modified, out.Size = &modified, info.Size()
	if req.Op == "read.info" {
		return out, f.Close()
	}
	if req.Offset < 0 || req.Offset > info.Size() || req.Length < 0 {
		f.Close()
		return out, failure("invalid_range", "offset outside file")
	}
	if req.Offset != 0 {
		if _, err := f.Seek(req.Offset, io.SeekStart); err != nil {
			f.Close()
			return out, err
		}
	}
	out.file, out.Length = f, info.Size()-req.Offset
	if req.Length > 0 {
		out.Length = min(out.Length, req.Length)
	}
	return out, nil
}

// Serve executes one file operation on an authenticated data stream. Failure
// metadata is sent before any response body, preserving permission and conflict
// errors even when an upload is rejected before its payload is consumed.
func (s *Service) Serve(ctx context.Context, stream io.ReadWriter) error {
	var req Request
	if err := protocol.ReadFrameJSON(stream, &req); err != nil {
		return err
	}
	switch req.Op {
	case "directory.receive":
		reply, err := receiveDirectory(ctx, req.Path, req.KeepBoth, stream)
		if err != nil {
			reply = Reply{Failure: fileFailure(err)}
		}
		return protocol.WriteFrameJSON(stream, reply)
	case "text.read":
		return s.streamText(ctx, req, stream)
	case "list":
		return listDirectory(ctx, req, stream)
	case "batch":
		return s.batch(ctx, req, stream)
	}
	var size int64
	if req.Op == "text.save" || req.Op == "text.create" {
		if req.Length < 0 || req.Length > 3*TextWriteLimit {
			return fmt.Errorf("invalid text save length %d", req.Length)
		}
		size = req.Length
	}
	if req.Op == "upload.write" {
		if req.Length < 0 || req.Length > UploadChunk {
			return fmt.Errorf("invalid upload length %d", req.Length)
		}
		size = req.Length
	}
	body := &io.LimitedReader{R: stream, N: size}
	out, err := s.execute(ctx, req, body)
	if out.file != nil {
		defer out.file.Close()
	}
	if _, readErr := io.Copy(io.Discard, body); readErr != nil {
		return readErr
	}
	if body.N != 0 {
		return io.ErrUnexpectedEOF
	}
	if err != nil {
		return protocol.WriteFrameJSON(stream, Reply{Path: out.Path, Failure: fileFailure(err)})
	}
	if out.data != nil {
		out.Length = -1
	}
	if err := protocol.WriteFrameJSON(stream, out.Reply); err != nil {
		return err
	}
	switch {
	case out.file != nil:
		_, err = io.CopyN(stream, out.file, out.Length)
	case out.data != nil:
		err = json.NewEncoder(stream).Encode(out.data)
	}
	return err
}
