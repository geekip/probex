package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"probex/internal/protocol"
	"slices"
	"sync"
)

type upload struct {
	owner string
	mu    sync.Mutex
	Upload
	file          *os.File
	prepared      os.FileInfo
	temporary     string
	overwrite     bool
	ifMatch       string
	preserveLinks bool
}

// HasPendingUploads includes the gaps between requests in a chunked upload.
func (s *Service) HasPendingUploads() bool {
	s.mu.Lock()
	uploads := slices.Collect(maps.Values(s.uploads))
	s.mu.Unlock()
	for _, u := range uploads {
		u.mu.Lock()
		pending := u.State == "uploading" || u.State == "prepared"
		u.mu.Unlock()
		if pending {
			return true
		}
	}
	return false
}

func (u *upload) cancel() error {
	if u.State == "completed" || u.State == "cancelled" {
		return nil
	}
	var closeErr error
	if u.file != nil {
		closeErr = u.file.Close()
		u.file = nil
	}
	removeErr := os.Remove(u.temporary)
	err := errors.Join(closeErr, removeErr)
	if err == nil {
		u.State = "cancelled"
	} else {
		u.State = "failed"
	}
	return err
}

func uploadPath(body UploadRequest) (string, error) {
	if body.Relative != "" {
		if body.Path != "" || body.Directory == "" || !filepath.IsLocal(body.Relative) {
			return "", errors.New("relative upload path must stay inside its directory")
		}
		return absolute(filepath.Join(body.Directory, body.Relative))
	}
	if body.Path == "" {
		return "", errors.New("upload path required")
	}
	return absolute(body.Path)
}
func (s *Service) createUpload(owner string, body UploadRequest) (Upload, error) {
	p, err := uploadPath(body)
	if err != nil || body.Size < 0 {
		return Upload{}, failure("invalid_request", "invalid upload path or size")
	}
	info, err := os.Lstat(p)
	if err == nil {
		if !body.Overwrite {
			return Upload{}, failure("exists", "destination exists")
		}
		if !info.Mode().IsRegular() {
			return Upload{}, failure("unsupported", "upload target must be a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Upload{}, err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".probex-upload-*")
	if err != nil {
		return Upload{}, err
	}
	id := body.ID
	if id == "" {
		id = protocol.RandomID()
	}
	u := &upload{owner: owner, Upload: Upload{ID: id, Path: p, Size: body.Size, State: "uploading"}, file: f, temporary: f.Name(), overwrite: body.Overwrite, ifMatch: body.IfMatch, preserveLinks: body.PreserveLinks}
	s.mu.Lock()
	if s.closed || s.deadOwners[u.owner] || s.uploads[u.ID] != nil {
		s.mu.Unlock()
		if err := u.cancel(); err != nil {
			return Upload{}, err
		}
		return Upload{}, failure("cancelled", "file owner ended or upload already exists")
	}
	snapshot := u.Upload
	s.uploads[u.ID] = u
	s.mu.Unlock()
	return snapshot, nil
}
func (s *Service) uploadOp(ctx context.Context, req Request, input io.Reader) (result Upload, opErr error) {
	id := req.ID
	s.mu.Lock()
	u := s.uploads[id]
	s.mu.Unlock()
	if u == nil {
		return Upload{}, failure("not_found", "upload not found")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if req.Owner != u.owner {
		return Upload{}, failure("unauthorized", "upload owner mismatch")
	}
	if req.Op == "upload.status" {
		return u.Upload, nil
	}
	if req.Op == "upload.cancel" {
		if err := u.cancel(); err != nil {
			return Upload{}, err
		}
		s.mu.Lock()
		delete(s.uploads, id)
		s.mu.Unlock()
		return u.Upload, nil
	}
	if u.State != "uploading" && !(u.State == "prepared" && req.Op == "upload.commit") {
		return Upload{}, failure("invalid_state", "upload is "+u.State)
	}
	if req.Op == "upload.write" {
		if req.Offset != u.Offset {
			return Upload{}, failure("offset_conflict", "upload offset does not match")
		}
		if req.Length < 0 || req.Length > UploadChunk || req.Length > u.Size-u.Offset {
			return Upload{}, failure("invalid_request", "chunk length is unknown or exceeds remaining size/8MiB")
		}
		n, err := io.CopyN(u.file, input, req.Length)
		u.Offset += n
		if err != nil {
			return Upload{}, err
		}
		return u.Upload, nil
	}
	if req.Op == "upload.commit" || req.Op == "upload.prepare" {
		if req.Op == "upload.prepare" && (!u.overwrite || u.preserveLinks || u.ifMatch != "") {
			return Upload{}, failure("invalid_request", "only regular overwrites can be prepared")
		}
		if u.Offset != u.Size {
			return Upload{}, failure("size_mismatch", "upload is incomplete")
		}
		if req.Op == "upload.prepare" {
			if err := ctx.Err(); err != nil {
				return Upload{}, err
			}
			info, err := u.file.Stat()
			if err != nil {
				return Upload{}, err
			}
			if err := u.closeFile(); err != nil {
				return Upload{}, err
			}
			u.prepared = info
			u.State = "prepared"
			return u.Upload, nil
		}
		s.mutations.Lock()
		defer s.mutations.Unlock()
		info, err := os.Lstat(u.Path)
		if err == nil && (!u.overwrite || !info.Mode().IsRegular()) {
			return Upload{}, failure("exists", "destination already exists or is not a regular file")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Upload{}, err
		}
		if u.ifMatch != "" {
			version, err := FileHash(u.Path)
			if err != nil {
				return Upload{}, err
			}
			if version != u.ifMatch {
				return Upload{}, failure("version_conflict", "file changed since it was opened")
			}
		}
		var count uint64
		if u.preserveLinks && info != nil {
			count, err = hardLinks(u.Path, info)
			if err != nil {
				return Upload{}, err
			}
		}
		if err := ctx.Err(); err != nil {
			return Upload{}, err
		}
		if u.prepared != nil {
			if err := u.openPrepared(); err != nil {
				return Upload{}, err
			}
			defer func() {
				if u.file != nil {
					opErr = errors.Join(opErr, u.closeFile())
				}
			}()
		}
		if info != nil && count <= 1 {
			if err := preserveOwner(u.file, info); err != nil {
				return Upload{}, err
			}
			if err := u.file.Chmod(info.Mode().Perm()); err != nil {
				return Upload{}, err
			}
			if err := preserveAccessACL(u.file, u.Path); err != nil {
				return Upload{}, err
			}
		}
		if err := u.file.Sync(); err != nil {
			return Upload{}, err
		}
		if err := u.closeFile(); err != nil {
			return Upload{}, err
		}
		if err := ctx.Err(); err != nil {
			u.State = "failed"
			return Upload{}, err
		}
		if count > 1 {
			err = commitLinkedFile(u.temporary, u.Path)
		} else if !u.overwrite {
			err = renameExclusive(u.temporary, u.Path)
		} else {
			err = os.Rename(u.temporary, u.Path)
		}
		if err != nil {
			u.State = "failed"
			return Upload{}, err
		}
		u.State = "completed"
		return u.Upload, nil
	}
	return Upload{}, failure("invalid_request", "unknown upload operation")
}

// Staged overwrites release their handles until all sources in a merge have been read.
func (u *upload) closeFile() error {
	err := u.file.Close()
	u.file = nil
	if err != nil {
		u.State = "failed"
	}
	return err
}

func (u *upload) openPrepared() error {
	info, err := os.Lstat(u.temporary)
	if err != nil {
		return err
	}
	if !os.SameFile(info, u.prepared) {
		return failure("version_conflict", "staged upload was replaced")
	}
	f, err := os.OpenFile(u.temporary, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	info, err = f.Stat()
	if err == nil && !os.SameFile(info, u.prepared) {
		err = failure("version_conflict", "staged upload was replaced")
	}
	if err != nil {
		return errors.Join(err, f.Close())
	}
	u.file = f
	return nil
}

func FileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "\"" + hex.EncodeToString(h.Sum(nil)) + "\"", nil
}

func (s *Service) cancelOwner(id string) error {
	if id == "" {
		return failure("invalid_request", "owner required")
	}
	s.mu.Lock()
	s.deadOwners[id] = true
	var list []*upload
	for _, u := range s.uploads {
		if u.owner == id {
			list = append(list, u)
		}
	}
	s.mu.Unlock()
	var failures []error
	for _, u := range list {
		u.mu.Lock()
		err := u.cancel()
		u.mu.Unlock()
		if err != nil {
			failures = append(failures, err)
		} else {
			s.mu.Lock()
			delete(s.uploads, u.ID)
			s.mu.Unlock()
		}
	}
	return errors.Join(failures...)
}
