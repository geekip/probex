// Package files implements filesystem operations on managed nodes.
package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const UploadChunk = 8 << 20

type Entry struct {
	Hidden         bool       `json:"hidden,omitempty"`
	Name           string     `json:"name"`
	Path           string     `json:"path"`
	Type           string     `json:"type"`
	Size           *int64     `json:"size,omitempty"`
	Modified       *time.Time `json:"mtime,omitempty"`
	Mode           *string    `json:"mode,omitempty"`
	UID            *uint32    `json:"uid,omitempty"`
	GID            *uint32    `json:"gid,omitempty"`
	Owner          *string    `json:"owner,omitempty"`
	Group          *string    `json:"group,omitempty"`
	LinkKind       string     `json:"link_kind,omitempty"`
	LinkTargetType string     `json:"link_target_type,omitempty"`
	LinkError      string     `json:"link_error,omitempty"`
}
type UploadRequest struct {
	ID            string `json:"id,omitempty"`
	Path          string `json:"path"`
	Directory     string `json:"directory,omitempty"`
	Relative      string `json:"relative,omitempty"`
	Size          int64  `json:"size"`
	Overwrite     bool   `json:"overwrite"`
	IfMatch       string `json:"if_match,omitempty"`
	PreserveLinks bool   `json:"preserve_links,omitempty"`
}
type Upload struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
	State  string `json:"state"`
}
type Service struct {
	closed     bool
	deadOwners map[string]bool
	mu         sync.Mutex
	mutations  sync.Mutex
	uploads    map[string]*upload
}

func New() *Service {
	return &Service{uploads: map[string]*upload{}, deadOwners: map[string]bool{}}
}

func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	list := s.uploads
	s.uploads = map[string]*upload{}
	s.mu.Unlock()
	var failures []error
	for _, u := range list {
		u.mu.Lock()
		if err := u.cancel(); err != nil {
			failures = append(failures, err)
		}
		u.mu.Unlock()
	}
	return errors.Join(failures...)
}

func absolute(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path is required: %w", os.ErrInvalid)
	}
	return filepath.Abs(path)
}
func kind(info fs.FileInfo) string {
	if info.Mode()&os.ModeSymlink != 0 {
		return "symlink"
	}
	if info.IsDir() {
		return "directory"
	}
	if info.Mode().IsRegular() {
		return "file"
	}
	return "special"
}
func entry(path string, info fs.FileInfo, fields string) Entry {
	e := Entry{Name: info.Name(), Path: path, Type: kind(info)}
	if e.Type == "symlink" {
		e.LinkKind = "symlink"
	} else if e.Type == "file" {
		if isShortcut(path) {
			e.LinkKind = "shortcut"
		} else if hardLinksFromInfo(info) > 1 {
			e.LinkKind = "hard"
		}
	}
	wanted := "," + fields + ","
	has := func(name string) bool { return strings.Contains(wanted, ","+name+",") }
	if has("size") {
		size := info.Size()
		e.Size = &size
	}
	if has("mtime") {
		stamp := info.ModTime()
		e.Modified = &stamp
	}
	metadata(&e, info, has)
	return e
}
func (s *Service) mutate(ctx context.Context, req Request) (any, error) {
	p, err := absolute(req.Path)
	if err != nil {
		return nil, err
	}
	s.mutations.Lock()
	defer s.mutations.Unlock()
	switch req.Op {
	case "mkdir":
		err = os.Mkdir(p, 0755)
	case "create":
		var f *os.File
		f, err = os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err == nil {
			err = f.Close()
		}
	case "copy", "rename":
		to, err := absolute(req.Destination)
		if err != nil {
			return nil, err
		}
		if req.Op == "rename" || !req.KeepBoth {
			if _, err := os.Lstat(to); err == nil {
				return nil, os.ErrExist
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if req.Op == "copy" {
			to, err = copyEntry(ctx, p, to, req.KeepBoth)
		} else {
			err = os.Rename(p, to)
		}
		return map[string]string{"path": to}, err
	case "remove":
		if req.Recursive {
			info, err := os.Lstat(p)
			if err != nil {
				return nil, err
			}
			if info.IsDir() {
				return map[string]bool{"ok": true}, os.RemoveAll(p)
			}
		}
		return map[string]bool{"ok": true}, os.Remove(p)
	}
	return map[string]string{"path": p}, err
}
