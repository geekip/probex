package files

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"probex/internal/protocol"
)

// listDirectory streams direct children in filesystem order. The browser
// chooses its own filters, columns and ordering from this single enumeration.
func listDirectory(ctx context.Context, req Request, stream io.Writer) error {
	path := req.Path
	var err error
	if req.Initial && path == "" {
		path, err = os.UserHomeDir()
	}
	if err == nil && req.Resolve && path != "" {
		var target Entry
		target, err = Resolve(path)
		if err == nil && target.Type != "directory" {
			err = failure("invalid_request", "not a directory")
		}
		path = target.Path
	}
	if err != nil {
		return protocol.WriteFrameJSON(stream, Reply{Failure: fileFailure(err)})
	}
	if path == "" {
		entries, ok, err := roots()
		if err != nil {
			return protocol.WriteFrameJSON(stream, Reply{Failure: fileFailure(err)})
		}
		if ok {
			if err := protocol.WriteFrameJSON(stream, Reply{Length: -1}); err != nil {
				return err
			}
			records := json.NewEncoder(stream)
			for _, e := range entries {
				if err := records.Encode(e); err != nil {
					return err
				}
			}
			return nil
		}
		path = string(filepath.Separator)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return protocol.WriteFrameJSON(stream, Reply{Failure: fileFailure(err)})
	}
	dir, err := os.Open(path)
	if err != nil {
		return protocol.WriteFrameJSON(stream, Reply{Failure: fileFailure(err)})
	}
	defer dir.Close()
	const chunk = 128
	entries, readErr := dir.ReadDir(chunk)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return protocol.WriteFrameJSON(stream, Reply{Failure: fileFailure(readErr)})
	}
	if err := protocol.WriteFrameJSON(stream, Reply{Path: path, Length: -1}); err != nil {
		return err
	}
	buffer := bufio.NewWriterSize(stream, 32<<10)
	records := json.NewEncoder(buffer)
	for {
		for _, d := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if err := records.Encode(directoryEntry(filepath.Join(path, d.Name()), info)); err != nil {
				return err
			}
		}
		if err := buffer.Flush(); err != nil {
			return err
		}
		if readErr == io.EOF {
			return nil
		}
		entries, readErr = dir.ReadDir(chunk)
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
	}
}

func directoryEntry(path string, info os.FileInfo) Entry {
	e := entry(path, info, "size,mtime,mode,owner,group")
	e.Hidden = hidden(info)
	if e.LinkKind == "symlink" || e.LinkKind == "shortcut" {
		target, err := Resolve(path)
		if err != nil {
			e.LinkError = err.Error()
		} else if target.Type == "file" || target.Type == "directory" {
			e.LinkTargetType = target.Type
		}
	}
	return e
}
