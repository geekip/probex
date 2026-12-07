package release

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"probex/internal/filelock"
)

// A slot belongs to a source, component and build target across releases.
// Its old binary stays readable until a complete verified replacement is ready.
func (s *Source) cachePath(o Offer) (string, error) {
	owner, err := cacheUserID()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(os.TempDir(), "probex-releases-"+owner)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !privateCacheDirectory(dir, info, owner) {
		return "", fmt.Errorf("release cache %s must be a private directory owned by the service account", dir)
	}
	key := sha256.Sum256([]byte(s.kind + "\x00" + s.root + "\x00" + o.Product + "\x00" + o.Target))
	return filepath.Join(dir, fmt.Sprintf("%x", key)), nil
}

func (s *Source) cachedDownload(ctx context.Context, address string, o Offer) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, binaryTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slot, err := s.cachePath(o)
	if err != nil {
		return nil, err
	}
	lock, err := filelock.OpenContext(ctx, slot+".lock")
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Only this lock holder can own a partial file; remove an interrupted
	// predecessor's partial without following it or disturbing the published slot.
	if err := os.Remove(slot + ".part"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	fi, err := os.Lstat(slot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= MaxBinarySize {
		data, err := readLocal(ctx, filepath.Dir(slot), filepath.Base(slot), MaxBinarySize)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if o.checkBinary(data) == nil {
			return data, nil
		}
	}
	return s.read(ctx, address, &o, nil, slot)
}
