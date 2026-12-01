package files

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
	"probex/internal/protocol"
)

const (
	TextWriteLimit = 2 << 20
	TextReadLimit  = 10 << 20
)

type TextOptions struct {
	Encoding  string `json:"encoding"`
	BOM       bool   `json:"bom,omitempty"`
	Version   string `json:"version,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type TextMeta struct {
	Path         string `json:"path"`
	Size         int64  `json:"size"`
	Encoding     string `json:"encoding"`
	BOM          bool   `json:"bom"`
	Version      string `json:"version"`
	Readonly     bool   `json:"readonly"`
	DownloadOnly bool   `json:"download_only"`
}

func textFile(path string) (TextMeta, error) {
	e, err := Resolve(path)
	if err != nil {
		return TextMeta{}, err
	}
	if e.Type != "file" || e.Size == nil {
		return TextMeta{}, failure("unsupported", "text editing requires a regular file")
	}
	return TextMeta{Path: e.Path, Size: *e.Size, Readonly: *e.Size > TextWriteLimit, DownloadOnly: *e.Size > TextReadLimit}, nil
}

func (s *Service) streamText(ctx context.Context, req Request, w io.Writer) error {
	meta, err := textFile(req.Path)
	if err != nil {
		return protocol.WriteFrameJSON(w, Reply{Failure: fileFailure(err)})
	}
	enc := "auto"
	if req.Text != nil && req.Text.Encoding != "" {
		enc = req.Text.Encoding
	}
	meta.Encoding = enc
	var f *os.File
	if !meta.DownloadOnly {
		f, err = os.Open(meta.Path)
		if err != nil {
			return protocol.WriteFrameJSON(w, Reply{Failure: fileFailure(err)})
		}
		defer f.Close()
	}
	if err := protocol.WriteFrameJSON(w, Reply{Length: -1, Text: &meta}); err != nil {
		return err
	}
	if f != nil {
		err = decodeTextStream(ctx, f, &meta, func(p []byte) error { return writeTextChunk(w, p) })
	}
	end := Reply{Text: &meta}
	if err != nil {
		end = Reply{Failure: fileFailure(err)}
	}
	if err := writeTextChunk(w, nil); err != nil {
		return err
	}
	return protocol.WriteFrameJSON(w, end)
}

// decodeTextStream hashes the original bytes as they are read, including BOM
// and line endings. Auto detection favors UTF-8 if the entire input is valid.
// ASCII is identical in either encoding and can be emitted immediately.
func decodeTextStream(ctx context.Context, f io.Reader, meta *TextMeta, emit func([]byte) error) error {
	if meta.Encoding != "auto" && meta.Encoding != "utf-8" && meta.Encoding != "gbk" {
		return failure("invalid_text", "encoding must be auto, utf-8 or gbk")
	}
	limited := &io.LimitedReader{R: f, N: meta.Size + 1}
	digest := sha256.New()
	reader := bufio.NewReader(io.TeeReader(limited, digest))
	prefix, err := reader.Peek(3)
	if err != nil && err != io.EOF {
		return err
	}
	bom := bytes.HasPrefix(prefix, utf8BOM)
	if bom {
		if meta.Encoding == "gbk" {
			return failure("invalid_text", "UTF-8 BOM conflicts with GBK; select UTF-8")
		}
		if _, err := reader.Discard(3); err != nil {
			return err
		}
		meta.Encoding, meta.BOM = "utf-8", true
	}
	var source io.Reader = reader
	if meta.Encoding == "auto" {
		var err error
		source, meta.Encoding, err = detectText(ctx, reader, emit)
		if err != nil {
			return err
		}
	}
	if meta.Encoding == "gbk" {
		source = simplifiedchinese.GBK.NewDecoder().Reader(source)
	}
	if err := emitText(ctx, source, meta.Encoding, emit); err != nil {
		return err
	}
	if limited.N != 1 {
		return failure("file_changed", "file size changed while opening; load again")
	}
	meta.Version = "\"" + hex.EncodeToString(digest.Sum(nil)) + "\""
	return nil
}

func detectText(ctx context.Context, r io.Reader, emit func([]byte) error) (io.Reader, string, error) {
	buf := make([]byte, textChunk)
	var pending []byte
	valid, gbkOffset := 0, 0
	gbk := simplifiedchinese.GBK.NewDecoder()
	var probe [4096]byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		n, err := r.Read(buf)
		chunk := buf[:n]
		if len(pending) == 0 {
			i := 0
			for i < len(chunk) && chunk[i] < utf8.RuneSelf {
				if invalidTextRune(rune(chunk[i])) {
					return nil, "", failure("invalid_text", "binary content cannot be opened as text")
				}
				i++
			}
			if i > 0 {
				if e := emit(chunk[:i]); e != nil {
					return nil, "", e
				}
			}
			chunk = chunk[i:]
		}
		pending = append(pending, chunk...)
		for valid < len(pending) && utf8.FullRune(pending[valid:]) {
			v, n := utf8.DecodeRune(pending[valid:])
			if v == utf8.RuneError && n == 1 {
				return io.MultiReader(bytes.NewReader(pending), r), "gbk", nil
			}
			valid += n
		}
		if err == io.EOF {
			enc := "utf-8"
			if valid < len(pending) {
				enc = "gbk"
			}
			return bytes.NewReader(pending), enc, nil
		}
		if err != nil {
			return nil, "", err
		}
		// Once a prefix cannot be decoded as GBK, UTF-8 text can be shown
		// immediately. Preserve the incomplete final GBK pair for the next read.
		for gbkOffset < len(pending) {
			nDst, nSrc, err := gbk.Transform(probe[:], pending[gbkOffset:], false)
			gbkOffset += nSrc
			if bytes.ContainsRune(probe[:nDst], utf8.RuneError) {
				return io.MultiReader(bytes.NewReader(pending), r), "utf-8", nil
			}
			if err == nil || err == transform.ErrShortSrc {
				break
			}
			if err != transform.ErrShortDst {
				return nil, "", err
			}
		}
	}
}

func emitText(ctx context.Context, r io.Reader, encoding string, emit func([]byte) error) error {
	buf := make([]byte, textChunk)
	left := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(buf[left:])
		b := buf[:left+n]
		end := 0
		for end < len(b) && utf8.FullRune(b[end:]) {
			v, width := utf8.DecodeRune(b[end:])
			if v == utf8.RuneError && (width == 1 || encoding == "gbk") {
				return failure("invalid_text", "invalid "+encoding+" text")
			}
			if invalidTextRune(v) {
				return failure("invalid_text", "binary content cannot be opened as text")
			}
			end += width
		}
		if end > 0 {
			if e := emit(b[:end]); e != nil {
				return e
			}
		}
		left = copy(buf, b[end:])
		if err == io.EOF {
			if left != 0 {
				return failure("invalid_text", "invalid "+encoding+" text")
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func invalidTextRune(v rune) bool {
	return v < 0x20 && v != '\t' && v != '\r' && v != '\n' && v != '\f' || v == 0x7f
}

func (s *Service) saveText(ctx context.Context, req Request, input io.Reader) (meta TextMeta, err error) {
	create := req.Op == "text.create"
	if create {
		meta.Path, err = absolute(req.Path)
	} else {
		meta, err = textFile(req.Path)
	}
	if err != nil {
		return
	}
	if meta.Readonly {
		return meta, failure("read_only", "files larger than 2MiB are read-only")
	}
	if req.Text == nil || (!create && !req.Text.Overwrite && req.Text.Version == "") {
		return meta, failure("version_required", "save requires the original file version")
	}
	raw, err := io.ReadAll(input)
	if err != nil {
		return meta, err
	}
	if int64(len(raw)) != req.Length {
		return meta, io.ErrUnexpectedEOF
	}
	data, err := encodeText(string(raw), req.Text.Encoding, req.Text.BOM)
	if err != nil {
		return meta, failure("invalid_text", err.Error())
	}
	if len(data) > TextWriteLimit {
		return meta, failure("text_too_large", "encoded text exceeds 2MiB")
	}
	if err := ctx.Err(); err != nil {
		return meta, err
	}
	version := req.Text.Version
	if req.Text.Overwrite || create {
		version = ""
	}
	u, err := s.createUpload(req.Owner, UploadRequest{Path: meta.Path, Size: int64(len(data)), Overwrite: !create, IfMatch: version, PreserveLinks: !create})
	if err != nil {
		return meta, err
	}
	operation := Request{Op: "upload.write", ID: u.ID, Owner: req.Owner, Length: int64(len(data))}
	defer func() {
		operation.Op = "upload.cancel"
		_, cleanup := s.uploadOp(ctx, operation, nil)
		var f *Failure
		if cleanup != nil && !(errors.As(cleanup, &f) && f.Code == "not_found") {
			err = errors.Join(err, cleanup)
		}
	}()
	if _, err = s.uploadOp(ctx, operation, bytes.NewReader(data)); err != nil {
		return meta, err
	}
	if err := ctx.Err(); err != nil {
		return meta, err
	}
	operation.Op = "upload.commit"
	if _, err = s.uploadOp(ctx, operation, nil); err != nil {
		return meta, err
	}
	meta.Size, meta.BOM, meta.Encoding = int64(len(data)), req.Text.BOM, req.Text.Encoding
	meta.Version = fmt.Sprintf("\"%x\"", sha256.Sum256(data))
	return meta, nil
}
