// Package filelock serializes local operations across processes.
package filelock

import (
	"context"
	"os"
	"time"
)

// Open takes an exclusive lock. Closing the handle releases it. Keep the file
// in place so every process waiting for this lock addresses the same inode.
func Open(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// OpenContext waits for the same inter-process lock as Open until ctx expires.
func OpenContext(ctx context.Context, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		acquired, err := tryLockFile(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if acquired {
			return f, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	f.Close()
	return nil, ctx.Err()
}
