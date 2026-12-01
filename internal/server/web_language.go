package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"

	"probex/internal/files"
	"probex/internal/protocol"
	"probex/internal/webtext"
)

type webLanguageKey struct{}

func withWebLanguage(ctx context.Context, r *http.Request) (context.Context, *atomic.Bool) {
	chinese := new(atomic.Bool)
	chinese.Store(webtext.Chinese(r))
	return context.WithValue(ctx, webLanguageKey{}, chinese), chinese
}

func webChinese(ctx context.Context) bool {
	lang, _ := ctx.Value(webLanguageKey{}).(*atomic.Bool)
	return lang != nil && lang.Load()
}

func webFileFailure(chinese bool, failure files.Failure) files.Failure {
	failure.Message = webtext.Detail(chinese, failure.Code, failure.Message, failure.Reason, failure.Args)
	return failure
}

func writeWebProblem(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	chinese := webtext.Chinese(r)
	writeLocalizedProblem(w, chinese, status, code, webtext.Message(chinese, code, message))
}

func writeHTTPFileFailure(w http.ResponseWriter, r *http.Request, failure files.Failure) {
	chinese := webtext.Chinese(r)
	failure = webFileFailure(chinese, failure)
	writeLocalizedProblem(w, chinese, failure.HTTPStatus(), failure.Code, failure.Message)
}

func writeLocalizedProblem(w http.ResponseWriter, chinese bool, status int, code, message string) {
	w.Header().Add("Vary", "Accept-Language")
	w.Header().Set("Content-Language", "en")
	if chinese {
		w.Header().Set("Content-Language", "zh")
	}
	body := map[string]string{"error": message}
	if code != "" {
		body["code"] = code
	}
	writeJSON(w, status, body)
}

func webResult(chinese bool, result any) any {
	if !chinese {
		return result
	}
	switch value := result.(type) {
	case protocol.Command:
		code := "command_failed"
		switch value.Status {
		case "timed_out":
			code = "command_timed_out"
		case "unknown":
			code = "command_unknown"
		}
		value.Error = webtext.Message(chinese, code, value.Error)
		return value
	case []protocol.Command:
		for i := range value {
			value[i] = webResult(chinese, value[i]).(protocol.Command)
		}
	case Forward:
		value.Error = webtext.Message(chinese, value.Status, value.Error)
		return value
	case []Forward:
		for i := range value {
			value[i] = webResult(chinese, value[i]).(Forward)
		}
	case download:
		value.Error = webtext.Message(chinese, "download_failed", value.Error)
		return value
	}
	return result
}

// These two operations send newline-delimited metadata. File contents and
// terminal output bypass this reader.
type webFileRecords struct {
	ctx     context.Context
	input   *bufio.Reader
	pending []byte
}

func (r *webFileRecords) Read(dst []byte) (int, error) {
	n := 0
	for n < len(dst) {
		if len(r.pending) == 0 {
			if n > 0 && r.input.Buffered() == 0 {
				break
			}
			line, err := r.input.ReadBytes('\n')
			if err != nil {
				return n, err
			}
			r.pending = webFileRecord(webChinese(r.ctx), line)
		}
		written := copy(dst[n:], r.pending)
		r.pending = r.pending[written:]
		n += written
	}
	return n, nil
}

func webFileRecord(chinese bool, line []byte) []byte {
	var row any
	switch {
	case bytes.Contains(line, []byte(`"failure":{`)):
		var result files.BatchResult
		if json.Unmarshal(line, &result) != nil || result.Failure == nil {
			return line
		}
		failure := webFileFailure(chinese, *result.Failure)
		result.Failure = &failure
		row = result
	case bytes.Contains(line, []byte(`"link_error":`)):
		var entry files.Entry
		if json.Unmarshal(line, &entry) != nil {
			return line
		}
		entry.LinkError = webtext.Message(chinese, "link_unavailable", entry.LinkError)
		row = entry
	default:
		return line
	}
	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(row); err != nil {
		return line
	}
	return out.Bytes()
}
