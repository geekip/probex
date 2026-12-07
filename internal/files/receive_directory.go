package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"probex/internal/protocol"
)

// Receive a directory through one file stream so that losing either endpoint
// releases the private staging directory. Only commit makes the result visible.
func receiveDirectory(ctx context.Context, target string, keepBoth bool, stream io.ReadWriter) (reply Reply, err error) {
	if !filepath.IsAbs(target) {
		return Reply{}, os.ErrInvalid
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".probex-copy-*")
	if err != nil {
		return Reply{}, err
	}
	defer func() {
		if stage != "" {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	if err := protocol.WriteFrameJSON(stream, Reply{Path: filepath.Base(stage)}); err != nil {
		return Reply{}, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return Reply{}, err
	}
	size, readErr := receiveDirectoryItems(ctx, root, stream)
	if err := errors.Join(readErr, root.Close()); err != nil {
		return Reply{}, err
	}
	published, err := publishCopiedEntry(ctx, stage, target, true, keepBoth)
	if err != nil {
		return Reply{}, err
	}
	stage = ""
	return Reply{Path: published, Size: size}, nil
}

func receiveDirectoryItems(ctx context.Context, root *os.Root, stream io.Reader) (int64, error) {
	var size int64
	for {
		var item Request
		if err := protocol.ReadFrameJSON(stream, &item); err != nil {
			return 0, err
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if item.Op == "commit" {
			return size, nil
		}
		relative, err := filepath.Localize(item.Path)
		if err != nil || relative == "." {
			return 0, os.ErrInvalid
		}

		switch item.Op {
		case "mkdir":
			err = root.Mkdir(relative, 0755)
		case "file":
			if item.Length < 0 {
				return 0, os.ErrInvalid
			}
			f, err := root.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return 0, err
			}
			n, writeErr := io.CopyN(f, stream, item.Length)
			if err := errors.Join(writeErr, f.Close()); err != nil {
				return 0, err
			}
			size += n
		default:
			err = os.ErrInvalid
		}
		if err != nil {
			return 0, err
		}
	}
}
