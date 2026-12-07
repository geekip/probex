package server

import (
	"log"
	"net"
	"net/netip"
	"probex/internal/protocol"
	"probex/internal/tunnel"
	"strconv"
	"sync"
	"time"
)

type udpVisitor struct {
	address netip.AddrPort
	last    time.Time
}
type udpForward struct {
	mu      sync.Mutex
	stream  *tunnel.Stream
	sources map[netip.AddrPort]uint64
	flows   map[uint64]udpVisitor
	next    uint64
	idle    time.Duration
}

func (u *udpForward) remove(id uint64) {
	if f, ok := u.flows[id]; ok {
		delete(u.sources, f.address)
		delete(u.flows, id)
	}
}
func (u *udpForward) reset(stream *tunnel.Stream) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	active := u.stream == stream
	if active {
		u.stream = nil
		clear(u.flows)
		clear(u.sources)
	}
	stream.Close()
	return active
}
func (s *Server) setForwardError(run *forwardRuntime, err error) {
	s.forwardsMu.Lock()
	previous := run.lastError
	run.lastError = ""
	if err != nil {
		run.lastError = err.Error()
	}
	changed := previous != run.lastError
	s.forwardsMu.Unlock()
	if changed {
		s.publishUpdate("forwards", run.config.NodeID, run.config.ID)
	}
}
func (s *Server) startUDPForward(run *forwardRuntime) {
	u := &udpForward{sources: map[netip.AddrPort]uint64{}, flows: map[uint64]udpVisitor{}, idle: tunnel.UDPIdleTimeout}
	run.wg.Go(func() { s.serveUDP(run, u) })
}

// An unused listener has no stream or expiry timer. An active stream wakes at
// the next visitor deadline and releases its update guard when the last expires.
func (s *Server) expireUDP(run *forwardRuntime, u *udpForward, stream *tunnel.Stream) {
	timer := time.NewTimer(u.idle)
	defer timer.Stop()
	for {
		select {
		case <-stream.Done():
			return
		case <-timer.C:
		}
		var expired []uint64
		wait := u.idle
		u.mu.Lock()
		if u.stream != stream {
			u.mu.Unlock()
			return
		}
		now := time.Now()
		for id, f := range u.flows {
			left := f.last.Add(u.idle).Sub(now)
			if left <= 0 {
				u.remove(id)
				expired = append(expired, id)
			} else {
				wait = min(wait, left)
			}
		}
		if len(u.flows) == 0 {
			u.stream = nil
			u.mu.Unlock()
			stream.Close()
			return
		}
		u.mu.Unlock()
		for _, id := range expired {
			if err := stream.WriteDatagram(tunnel.Datagram{Flow: id, Close: true}); err != nil {
				if u.reset(stream) {
					s.setForwardError(run, err)
				}
				return
			}
		}
		timer.Reset(wait)
	}
}
func (s *Server) serveUDP(run *forwardRuntime, u *udpForward) {
	b := make([]byte, tunnel.MaxDatagram)
	defer func() {
		u.mu.Lock()
		stream := u.stream
		u.mu.Unlock()
		if stream != nil {
			u.reset(stream)
		}
	}()
	for {
		n, source, err := run.udp.ReadFromUDPAddrPort(b)
		if err != nil {
			if run.ctx.Err() == nil {
				s.forwardsMu.Lock()
				run.listenError = err.Error()
				s.forwardsMu.Unlock()
				s.publishUpdate("forwards", run.config.NodeID, run.config.ID)
			}
			return
		}
		u.mu.Lock()
		stream := u.stream
		if stream == nil {
			u.mu.Unlock()
			// Only this first packet is retained during setup. Kernel UDP buffers are finite.
			stream, err = s.openStream(run.ctx, run.config.NodeID, protocol.Message{Purpose: "udp", Target: net.JoinHostPort(run.config.TargetHost, strconv.Itoa(run.config.TargetPort))})
			if err != nil {
				s.setForwardError(run, err)
				continue
			}
			s.setForwardError(run, nil)
			u.mu.Lock()
			u.stream = stream
			run.wg.Go(func() { s.udpReplies(run, u, stream) })
			run.wg.Go(func() { s.expireUDP(run, u, stream) })
		}
		id := u.sources[source]
		if id == 0 {
			u.next++
			id = u.next
			u.sources[source] = id
		}
		u.flows[id] = udpVisitor{address: source, last: time.Now()}
		u.mu.Unlock()
		if err := stream.WriteDatagram(tunnel.Datagram{Flow: id, Data: b[:n]}); err != nil {
			if u.reset(stream) {
				s.setForwardError(run, err)
			}
		}
	}
}
func (s *Server) udpReplies(run *forwardRuntime, u *udpForward, stream *tunnel.Stream) {
	defer u.reset(stream)
	for {
		d, err := stream.ReadDatagram()
		if err != nil {
			if u.reset(stream) && run.ctx.Err() == nil {
				s.setForwardError(run, err)
			}
			return
		}
		u.mu.Lock()
		f, ok := u.flows[d.Flow]
		if d.Close {
			u.remove(d.Flow)
			if u.stream == stream && len(u.flows) == 0 {
				u.stream = nil
				u.mu.Unlock()
				return
			}
			u.mu.Unlock()
			continue
		}
		if ok {
			f.last = time.Now()
			u.flows[d.Flow] = f
		}
		u.mu.Unlock()
		if !ok {
			continue
		}
		run.udp.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := run.udp.WriteToUDPAddrPort(d.Data, f.address); err != nil {
			if run.ctx.Err() != nil {
				return
			}
			log.Printf("UDP visitor flow %d: %v", d.Flow, err)
			u.mu.Lock()
			u.remove(d.Flow)
			u.mu.Unlock()
			if err := stream.WriteDatagram(tunnel.Datagram{Flow: d.Flow, Close: true}); err != nil {
				return
			}
		}
	}
}
