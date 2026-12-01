package files

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"probex/internal/protocol"
)

type BatchItem struct {
	Path        string `json:"path"`
	Destination string `json:"destination,omitempty"`
	Recursive   bool   `json:"recursive,omitempty"`
}
type BatchResult struct {
	Path        string   `json:"path"`
	Destination string   `json:"destination,omitempty"`
	Type        string   `json:"type,omitempty"`
	Failure     *Failure `json:"failure,omitempty"`
}

func (s *Service) batch(ctx context.Context, req Request, stream io.ReadWriter) error {
	if req.Length < 0 {
		return failure("invalid_request", "invalid batch length")
	}
	body := &io.LimitedReader{R: stream, N: req.Length}
	records := bufio.NewScanner(body)
	// A row can contain two fully JSON-escaped Windows paths (32K UTF-16 units each).
	records.Buffer(make([]byte, 4096), 1<<20)
	var items []BatchItem
	var problem error
	for records.Scan() {
		var item BatchItem
		if err := json.Unmarshal(records.Bytes(), &item); err != nil {
			problem = err
			break
		}
		items = append(items, item)
	}
	if problem == nil {
		problem = records.Err()
	}
	// Finish receiving the manifest before changing any files. A caller
	// disconnecting mid-upload has not submitted the batch.
	if _, err := io.Copy(io.Discard, body); err != nil {
		return err
	}
	if body.N != 0 {
		return io.ErrUnexpectedEOF
	}
	if problem != nil {
		return protocol.WriteFrameJSON(stream, Reply{Failure: failure("invalid_request", problem.Error())})
	}
	switch req.Action {
	case "remove", "rename", "copy", "mkdir", "stat":
	default:
		return protocol.WriteFrameJSON(stream, Reply{Failure: failure("invalid_request", "unknown batch action")})
	}
	if err := protocol.WriteFrameJSON(stream, Reply{Length: -1}); err != nil {
		return err
	}
	buf := bufio.NewWriterSize(stream, 32<<10)
	out := json.NewEncoder(buf)
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := BatchResult{Path: item.Path, Destination: item.Destination}
		err := s.batchItem(ctx, req.Action, item, req.KeepBoth, &row)
		if err != nil {
			row.Failure = fileFailure(err)
		}
		if err := out.Encode(row); err != nil {
			return err
		}
		if (i+1)%128 == 0 {
			if err := buf.Flush(); err != nil {
				return err
			}
		}
	}
	return buf.Flush()
}

func (s *Service) batchItem(ctx context.Context, action string, item BatchItem, keepBoth bool, row *BatchResult) error {
	if action == "stat" {
		p, err := absolute(item.Path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		row.Type = kind(info)
		return nil
	}
	value, err := s.mutate(ctx, Request{Op: action, Path: item.Path, Destination: item.Destination, Recursive: item.Recursive, KeepBoth: keepBoth})
	if action == "copy" && err == nil {
		row.Destination = value.(map[string]string)["path"]
	}
	if action == "mkdir" && errors.Is(err, os.ErrExist) {
		info, statErr := os.Lstat(item.Path)
		if statErr != nil {
			return statErr
		}
		if info.IsDir() {
			err = nil
		}
	}
	return err
}
