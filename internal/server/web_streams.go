package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"probex/internal/files"
	"probex/internal/webtext"
)

const webStreamLimit = 48

func writeBrowserJSON(ctx context.Context, conn browserPackets, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

type browserWrite struct {
	ctx context.Context
	filePacket
	done chan error
}

// Only this writer calls WebSocket.Write. Canceling an individual stream does
// not cancel a write on the underlying socket used by other streams.
type browserWriter struct {
	ctx     context.Context
	conn    *websocket.Conn
	control chan browserWrite
	bulk    chan browserWrite
}

func (w *browserWriter) run(cancel context.CancelFunc) {
	defer cancel()
	for {
		var item browserWrite
		select {
		case <-w.ctx.Done():
			return
		case item = <-w.control:
		default:
			select {
			case <-w.ctx.Done():
				return
			case item = <-w.control:
			case item = <-w.bulk:
			}
		}
		if err := item.ctx.Err(); err != nil {
			item.done <- err
			continue
		}
		ctx, stop := context.WithTimeout(w.ctx, 5*time.Second)
		err := w.conn.Write(ctx, item.kind, item.data)
		stop()
		item.done <- err
		if err != nil {
			return
		}
	}
}

func (w *browserWriter) write(ctx context.Context, kind websocket.MessageType, data []byte, bulk bool) error {
	queue := w.control
	if bulk {
		queue = w.bulk
	}
	item := browserWrite{ctx, filePacket{kind, data}, make(chan error, 1)}
	select {
	case queue <- item:
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
	select {
	case err := <-item.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
}

func (w *browserWriter) json(ctx context.Context, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return w.write(ctx, websocket.MessageText, data, false)
}

type webStreamFrame struct {
	Type   string          `json:"type"`
	Stream uint32          `json:"stream"`
	Frame  json.RawMessage `json:"frame,omitempty"`
}

type webStream struct {
	id      uint32
	bulk    bool
	ctx     context.Context
	cancel  context.CancelFunc
	packets chan filePacket
	writer  *browserWriter
}

func (s *webStream) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case p := <-s.packets:
		return p.kind, p.data, nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (s *webStream) Write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	if kind == websocket.MessageText {
		return s.writer.json(ctx, webStreamFrame{Type: "stream", Stream: s.id, Frame: data})
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, len(data)+4), s.id)
	return s.writer.write(ctx, kind, append(frame, data...), s.bulk)
}

type webStreams struct {
	mu      sync.Mutex
	active  map[uint32]*webStream
	workers sync.WaitGroup
}

func (m *webStreams) open(s *Server, owner *fileOwner, message webStreamFrame) error {
	var request struct {
		Node    string        `json:"node"`
		CWD     string        `json:"cwd"`
		Request files.Request `json:"request"`
	}
	if message.Stream == 0 || json.Unmarshal(message.Frame, &request) != nil {
		return errors.New("invalid stream request")
	}
	m.mu.Lock()
	if m.active[message.Stream] != nil {
		m.mu.Unlock()
		return errors.New("stream already open")
	}
	if len(m.active) >= webStreamLimit {
		m.mu.Unlock()
		return owner.writer.json(owner.ctx, webStreamFrame{Type: "stream.end", Stream: message.Stream, Frame: json.RawMessage(strconv.Quote(webtext.Message(webChinese(owner.ctx), "", "stream limit reached")))})
	}
	ctx, cancel := context.WithCancel(owner.ctx)
	bulk := message.Type == "file.open"
	queueSize := 8
	if !bulk {
		// xterm can acknowledge a full output window in a single parse pass.
		queueSize += terminalOutputWindow
	}
	stream := &webStream{message.Stream, bulk, ctx, cancel, make(chan filePacket, queueSize), owner.writer}
	m.active[stream.id] = stream
	m.mu.Unlock()
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer cancel()
		if stream.bulk {
			s.serveWebFile(ctx, cancel, owner, stream, request.Node, request.Request)
		} else {
			s.serveWebTerminal(ctx, cancel, stream, request.Node, request.CWD)
		}
		m.mu.Lock()
		delete(m.active, stream.id)
		m.mu.Unlock()
		owner.writer.json(owner.ctx, webStreamFrame{Type: "stream.end", Stream: stream.id})
	}()
	return nil
}

func (m *webStreams) route(id uint32, kind websocket.MessageType, data []byte, cancel bool) {
	m.mu.Lock()
	stream := m.active[id]
	m.mu.Unlock()
	if stream == nil {
		return
	}
	if cancel {
		stream.cancel()
		return
	}
	select {
	case stream.packets <- filePacket{kind, data}:
	case <-stream.ctx.Done():
	default:
		stream.cancel()
	}
}
