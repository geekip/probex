package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"probex/internal/protocol"
)

const ingressTimeout = 10 * time.Second

// browserListener hands classified sockets to net/http. TLS sockets stay
// *tls.Conn so request TLS state and HTTP/2 negotiation remain available.
type browserListener struct {
	addr   net.Addr
	ready  chan net.Conn
	ctx    context.Context
	cancel context.CancelFunc
}

func (l *browserListener) Addr() net.Addr { return l.addr }
func (l *browserListener) Close() error {
	l.cancel()
	return nil
}

func (l *browserListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.ready:
		return conn, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

// Serve accepts native and, when enabled, browser connections until ctx is canceled.
func (s *Server) Serve(ctx context.Context, listener net.Listener, tlsConfig *tls.Config) error {
	var handler http.Handler
	if !s.config.DisableWeb {
		handler = s.Handler()
	}
	return serveIngress(ctx, listener, tlsConfig, handler, s.serveNative)
}

func serveIngress(ctx context.Context, listener net.Listener, tlsConfig *tls.Config, handler http.Handler, native func(context.Context, net.Conn)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if tlsConfig != nil {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.NextProtos = []string{protocol.NativeALPN}
		if handler != nil {
			tlsConfig.NextProtos = append(tlsConfig.NextProtos, "h2", "http/1.1")
		}
	}
	var web *browserListener
	var srv *http.Server
	var httpDone chan error
	if handler != nil {
		web = &browserListener{listener.Addr(), make(chan net.Conn), ctx, cancel}
		srv = &http.Server{Handler: handler, ReadHeaderTimeout: ingressTimeout, IdleTimeout: 90 * time.Second,
			BaseContext: func(net.Listener) context.Context { return ctx },
		}
		httpDone = make(chan error, 1)
		go func() { httpDone <- srv.Serve(web) }()
	}
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	var workers sync.WaitGroup
	var acceptErr error
	for {
		conn, err := listener.Accept()
		if err != nil {
			acceptErr = err
			break
		}
		workers.Go(func() { routeIngress(ctx, conn, tlsConfig, web, native) })
	}
	cancel()
	var err error
	if srv != nil {
		shutdown, finish := context.WithTimeout(context.Background(), 5*time.Second)
		err = srv.Shutdown(shutdown)
		finish()
		if err != nil {
			srv.Close()
		}
	}
	workers.Wait()
	if httpDone != nil {
		if httpErr := <-httpDone; httpErr != nil && !errors.Is(httpErr, http.ErrServerClosed) && !errors.Is(httpErr, net.ErrClosed) {
			return httpErr
		}
	}
	if !errors.Is(acceptErr, net.ErrClosed) {
		return acceptErr
	}
	return err
}

// Preserve bytes buffered while classifying the plaintext connection.
type peekedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func routeIngress(ctx context.Context, raw net.Conn, tlsConfig *tls.Config, web *browserListener, native func(context.Context, net.Conn)) {
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	if err := raw.SetDeadline(time.Now().Add(ingressTimeout)); err != nil {
		raw.Close()
		return
	}
	var conn net.Conn
	var isNative bool
	if tlsConfig != nil {
		secure := tls.Server(raw, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			raw.Close()
			return
		}
		conn = secure
		isNative = secure.ConnectionState().NegotiatedProtocol == protocol.NativeALPN
	} else {
		reader := bufio.NewReader(raw)
		first, err := reader.Peek(1)
		if err != nil {
			raw.Close()
			return
		}
		// The native preface starts with NUL, outside the HTTP method alphabet.
		isNative = first[0] == protocol.NativePreface[0]
		conn = &peekedConn{raw, reader}
	}
	if isNative {
		defer conn.Close()
		native(ctx, conn)
		return
	}
	if web == nil {
		raw.Close()
		return
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		raw.Close()
		return
	}
	stop() // HTTP owns the connection after Accept returns it.
	select {
	case web.ready <- conn:
	case <-ctx.Done():
		raw.Close()
	}
}
