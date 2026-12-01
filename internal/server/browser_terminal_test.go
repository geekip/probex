package server_test

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"probex/internal/protocol"
)

func writeTerminal(ctx context.Context, c *websocket.Conn, m protocol.Message) error {
	if m.Type == "input" {
		return c.Write(ctx, websocket.MessageBinary, m.Data)
	}
	return wsjson.Write(ctx, c, m)
}
func readTerminal(ctx context.Context, c *websocket.Conn, m *protocol.Message) error {
	kind, b, err := c.Read(ctx)
	if err != nil {
		return err
	}
	if kind == websocket.MessageBinary {
		*m = protocol.Message{Type: "term_output", Data: b}
		return c.Write(ctx, websocket.MessageText, []byte("ack"))
	}
	return json.Unmarshal(b, m)
}
