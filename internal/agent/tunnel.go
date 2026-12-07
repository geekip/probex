package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"probex/internal/protocol"
	"probex/internal/release"
	"probex/internal/tunnel"
	"time"
)

func (s *session) startStream(m protocol.Message) error {
	if m.ID == "" || m.Ticket == "" {
		return fmt.Errorf("invalid stream request")
	}
	if !s.capabilities.Allows(m.Purpose) {
		return s.send(protocol.Message{Type: "stream_error", ID: m.ID, Error: m.Purpose + " disabled by Agent configuration"})
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if m.Purpose == "release" {
		if s.updateTarget == "" || m.Release == nil {
			return s.send(protocol.Message{Type: "stream_error", ID: m.ID, Error: "agent updates disabled or missing release metadata"})
		}
		if err := m.Release.Verify("agent", protocol.Version, s.updateTarget); err != nil {
			return s.send(protocol.Message{Type: "stream_error", ID: m.ID, Error: err.Error()})
		}
		ctx, cancel = context.WithTimeout(s.ctx, 5*time.Minute)
	} else {
		ctx, cancel = context.WithCancel(s.ctx)
	}
	s.mu.Lock()
	if _, exists := s.streams[m.ID]; exists {
		s.mu.Unlock()
		cancel()
		return fmt.Errorf("duplicate stream ID")
	}
	if s.updating || m.Purpose == "release" && s.busyForRelease() {
		s.mu.Unlock()
		cancel()
		return s.send(protocol.Message{Type: "stream_error", ID: m.ID, Error: "agent busy"})
	}
	if m.Purpose == "release" {
		s.updating = true
	} else {
		s.streamWorkers.Add(1)
	}
	s.streams[m.ID] = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if m.Purpose != "release" {
			defer s.streamWorkers.Done()
		}
		defer cancel()
		defer func() {
			s.mu.Lock()
			delete(s.streams, m.ID)
			if m.Purpose == "release" && !s.installed {
				s.updating = false
			}
			s.mu.Unlock()
		}()
		if err := s.runStream(ctx, m); err != nil && ctx.Err() == nil {
			if err := s.send(protocol.Message{Type: "stream_error", ID: m.ID, Error: err.Error()}); err != nil {
				s.conn.Close()
			}
		}
	}()
	return nil
}

// The caller holds s.mu. Canceled streams finish cleanup before the final install check.
func (s *session) busyForRelease() bool {
	if len(s.commandBusy) != 0 {
		return true
	}
	for _, cancel := range s.streams {
		if cancel != nil {
			return true
		}
	}
	return len(s.streams) == 0 && s.hasPendingUploads()
}

func (s *session) runStream(ctx context.Context, m protocol.Message) error {
	if m.Purpose != "tcp" && m.Purpose != "udp" && m.Purpose != "file" && m.Purpose != "terminal" && m.Purpose != "release" {
		return fmt.Errorf("unsupported stream purpose %q", m.Purpose)
	}
	setup, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var target net.Conn
	if m.Purpose == "tcp" {
		var err error
		target, err = (&net.Dialer{}).DialContext(setup, "tcp", m.Target)
		if err != nil {
			return err
		}
		defer target.Close()
	}
	var terminal *terminalSession
	running := false
	if m.Purpose == "terminal" {
		var err error
		terminal, err = s.prepareTerminal(ctx, m)
		if err != nil {
			return err
		}
		defer func() {
			if !running {
				drained := make(chan struct{})
				go func() { io.Copy(io.Discard, terminal.console); close(drained) }()
				terminal.console.Close()
				terminal.console.Wait()
				<-drained
				s.releaseTerminal(terminal)
			}
		}()
	}

	conn, err := s.dial(setup, protocol.NativeHello{Purpose: "data", NodeID: s.nodeID, Token: s.token, StreamID: m.ID, StreamPurpose: m.Purpose, Ticket: m.Ticket})
	if err != nil {
		return err
	}
	defer conn.Close()
	var reply protocol.Message
	if err := protocol.NewNativeSession(conn).ReadJSON(setup, &reply); err != nil {
		return err
	}
	if reply.Type == "error" {
		return fmt.Errorf("data connection: %s", reply.Error)
	}
	if reply.Type != "welcome" || reply.Version != protocol.NativeWireVersion || reply.ID != s.nodeID {
		return fmt.Errorf("invalid data connection welcome")
	}
	stop()
	stream := tunnel.New(ctx, conn)
	if m.Purpose == "release" {
		return s.receiveRelease(ctx, stream, *m.Release)
	}
	if m.Purpose == "terminal" {
		running = true
		return s.runTerminal(terminal, stream)
	}
	if m.Purpose == "file" {
		return s.proxyFile(ctx, stream)
	}
	if m.Purpose == "udp" {
		return proxyUDP(ctx, stream, m.Target, tunnel.UDPIdleTimeout)
	}
	return tunnel.Bridge(ctx, stream, target.(*net.TCPConn))
}

func (s *session) receiveRelease(ctx context.Context, stream *tunnel.Stream, offer release.Offer) error {
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, release.MaxBinarySize+1))
	if err == nil {
		s.streamWorkers.Wait()
		err = ctx.Err()
	}
	if err == nil && s.hasPendingUploads() {
		err = errors.New("agent busy")
	}
	if err == nil {
		err = release.Install(offer, "agent", protocol.Version, s.updateTarget, data)
	}
	reply := protocol.Message{Type: "release_installed"}
	if err != nil {
		reply.Type, reply.Error = "error", err.Error()
		log.Printf("agent update %s: %v", offer.Version, err)
	} else {
		s.installed = true
		defer s.stop()
		log.Printf("installed agent %s; restarting", offer.Version)
	}
	return protocol.WriteFrameJSON(stream, reply)
}
