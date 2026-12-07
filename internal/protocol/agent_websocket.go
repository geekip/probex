package protocol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/coder/websocket"
)

const AgentWebSocketPath = "/ws/agent"

var ErrAgentUpgrade = errors.New("server did not accept the Agent WebSocket upgrade; check the server URL and proxy configuration")

func ParseAgentEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid Agent server URL: %w", err)
	}
	switch u.Scheme {
	case "tcp", "tls":
		return ParseNativeEndpoint(raw)
	case "ws", "wss":
	default:
		return nil, errors.New("Agent server URL must use ws://, wss://, tcp:// or tls://")
	}
	if u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("Agent server URL must contain a host and optional path, without credentials, query or fragment")
	}
	if strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[") {
		return nil, errors.New("enclose IPv6 addresses in brackets")
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid server port")
		}
	}
	if u.EscapedPath() == "" || u.EscapedPath() == "/" {
		u.Path = AgentWebSocketPath
	}
	return u, nil
}

// NewAgentDialer uses one configured endpoint for registration, control and data.
func NewAgentDialer(rawURL string, caPEM []byte, skipTLSVerify bool) (func(context.Context, NativeHello) (net.Conn, error), error) {
	u, err := ParseAgentEndpoint(rawURL)
	if err != nil {
		return nil, err
	}
	config, err := clientTLSConfig(caPEM)
	if err != nil {
		return nil, err
	}
	config.InsecureSkipVerify = skipTLSVerify
	if u.Scheme == "tcp" || u.Scheme == "tls" {
		return nativeDialer(u, config), nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = config
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	opts := &websocket.DialOptions{HTTPClient: &http.Client{
		Transport: transport,
		// Never send the opening frame with node credentials to a redirect target.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	endpoint := u.String()
	return func(ctx context.Context, hello NativeHello) (net.Conn, error) {
		ws, resp, err := websocket.Dial(ctx, endpoint, opts)
		if err != nil {
			if resp != nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
				return nil, fmt.Errorf("%w: %w", ErrAgentUpgrade, err)
			}
			return nil, err
		}
		// The setup deadline ends after the welcome frame. The caller owns the
		// established connection until it closes the session.
		conn := websocket.NetConn(context.WithoutCancel(ctx), ws, websocket.MessageBinary)
		return sendOpeningFrame(ctx, conn, hello)
	}, nil
}
