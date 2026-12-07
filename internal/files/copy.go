package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// copyEntry stages a complete entry beside its destination before publishing it.
// Symlinks are copied as links; their targets are never traversed.
func copyEntry(ctx context.Context, from, to string, keepBoth bool) (target string, err error) {
	info, err := os.Lstat(from)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		source, err := filepath.EvalSymlinks(from)
		if err != nil {
			return "", err
		}
		relative, err := filepath.Rel(source, parent)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("cannot copy a directory into itself: %w", os.ErrInvalid)
		}
	}
	staging, err := os.MkdirTemp(parent, ".probex-copy-*")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(staging)) }()
	destination := filepath.Join(staging, "entry")
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		switch {
		case d.IsDir():
			return os.Mkdir(target, info.Mode().Perm()|0700)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			input, err := os.Open(path)
			if err != nil {
				return err
			}
			defer input.Close()
			output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(output, &copyReader{ctx, input})
			return errors.Join(copyErr, output.Close())
		default:
			return fmt.Errorf("cannot copy special file %s: %w", path, os.ErrInvalid)
		}
	})
	if err != nil {
		return "", err
	}
	// Restore directory permissions after their children have been created.
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		return os.Chmod(filepath.Join(destination, relative), info.Mode().Perm())
	})
	if err != nil {
		return "", err
	}
	return publishCopiedEntry(ctx, destination, to, info.IsDir(), keepBoth)
}

func publishCopiedEntry(ctx context.Context, from, to string, directory, keepBoth bool) (string, error) {
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := numberedPath(to, directory, i)
		err := renameExclusive(from, candidate)
		if err == nil || !keepBoth || !errors.Is(err, os.ErrExist) {
			return candidate, err
		}
	}
}

func numberedPath(path string, directory bool, index int) string {
	if index == 0 {
		return path
	}
	name := filepath.Base(path)
	ext := filepath.Ext(name)
	if directory || ext == name {
		ext = ""
	}
	return filepath.Join(filepath.Dir(path), fmt.Sprintf("%s_%d%s", strings.TrimSuffix(name, ext), index, ext))
}

func availableName(ctx context.Context, path string) (string, error) {
	path, err := absolute(path)
	if err != nil {
		return "", err
	}
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := numberedPath(path, false, i)
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
}

type copyReader struct {
	ctx   context.Context
	input io.Reader
}

func (r *copyReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.input.Read(b)
}
