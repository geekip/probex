package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"runtime"
	"time"

	"probex/internal/protocol"
	"probex/internal/release"
)

type releaseCandidate struct {
	offer release.Offer
	url   string
}

func candidate(component release.Component, product, target string) releaseCandidate {
	return releaseCandidate{component.Offer(product, target), component.Assets[target].URL}
}

type cachedRelease struct {
	downloadFailed bool
	releaseCandidate
	data []byte
}

func (s *Server) checkReleases(ctx context.Context, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	target := runtime.GOOS + "-" + runtime.GOARCH
	var serverRelease cachedRelease
	for {
		manifest, err := s.config.releaseSource.Fetch(ctx)
		if err == nil {
			if manifest.Server.Available(protocol.Version, target) {
				c := candidate(manifest.Server, "server", target)
				if s.updateServer(ctx, c, &serverRelease) {
					return release.ErrRestart
				}
			} else {
				serverRelease = cachedRelease{}
			}
			s.mu.Lock()
			changed := s.agentRelease.Version != manifest.Agent.Version
			s.agentRelease = manifest.Agent
			if changed {
				if s.cancelAgentDownloads != nil {
					s.cancelAgentDownloads()
				}
				s.agentDownloadCtx, s.cancelAgentDownloads = context.WithCancel(s.lifetime)
				clear(s.releaseCache)
				for id, p := range s.peers {
					s.selectAgentRelease(id, p)
				}
			}
			s.mu.Unlock()
		} else if ctx.Err() == nil {
			log.Printf("release check: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *Server) updateServer(ctx context.Context, c releaseCandidate, staged *cachedRelease) bool {
	target := runtime.GOOS + "-" + runtime.GOARCH
	if staged.releaseCandidate != c || staged.downloadFailed {
		*staged = cachedRelease{releaseCandidate: c}
		err := c.offer.Verify("server", protocol.Version, target)
		if err == nil {
			staged.data, err = s.config.releaseSource.Download(ctx, c.url, c.offer)
			staged.downloadFailed = err != nil
		}
		if err != nil {
			log.Printf("server update %s: %v", c.offer.Version, err)
			return false
		}
	}
	if staged.data == nil {
		return false
	}
	// Keep serving during discovery/download and while commands or streams are active.
	s.mu.Lock()
	for _, p := range s.peers {
		if p.updating || p.busy() {
			s.mu.Unlock()
			return false
		}
	}
	s.restarting = true
	s.mu.Unlock()
	err := ctx.Err()
	if err == nil {
		err = release.Install(c.offer, "server", protocol.Version, target, staged.data)
	}
	staged.data = nil
	if err != nil {
		log.Printf("server update %s: %v", c.offer.Version, err)
		s.mu.Lock()
		s.restarting = false
		for id, p := range s.peers {
			s.deliverAgentRelease(id, p)
		}
		s.mu.Unlock()
		return false
	}
	log.Printf("installed server %s; restarting", c.offer.Version)
	return true
}

// Select on connection or when the published Agent version changes.
// The caller holds s.mu here and when delivering the selected release.
func (s *Server) selectAgentRelease(id string, p *peer) {
	if p.updating {
		return // A successful install reconnects and selects the latest release then.
	}
	p.pendingRelease = nil
	component := s.agentRelease
	if p.updateTarget == "" || !component.Available(p.agentVersion, p.updateTarget) {
		return
	}
	log.Printf("update available: agent %s %s -> %s (%s)", id, p.agentVersion, component.Version, p.updateTarget)
	if !p.installUpdates || s.closed {
		return
	}
	c := candidate(component, "agent", p.updateTarget)
	entry := s.releaseCache[p.updateTarget]
	if entry == nil || entry.releaseCandidate != c {
		if err := c.offer.Verify("agent", p.agentVersion, p.updateTarget); err != nil {
			log.Printf("agent update %s (%s): %v", c.offer.Version, p.updateTarget, err)
			return
		}
		if s.releaseCache == nil {
			s.releaseCache = make(map[string]*cachedRelease)
		}
		ctx := s.agentDownloadCtx
		entry = &cachedRelease{releaseCandidate: c}
		s.releaseCache[p.updateTarget] = entry
		s.agents.Go(func() { s.downloadAgentRelease(ctx, entry) })
	}
	p.pendingRelease = entry
	s.deliverAgentRelease(id, p)
}

// The caller holds s.mu. Logical file tasks can span several data streams.
func (p *peer) busy() bool {
	return p.command != "" || len(p.streams) != 0 || p.fileTasks != 0 || len(p.uploadOwners) != 0
}

func (s *Server) deliverAgentRelease(id string, p *peer) {
	entry := p.pendingRelease
	if entry == nil || entry.data == nil || s.closed || s.restarting || s.peers[id] != p || p.ctx.Err() != nil || p.busy() {
		return
	}
	p.pendingRelease = nil
	p.updating = true
	s.agents.Go(func() {
		if err := s.pushRelease(id, p, entry); err != nil {
			s.mu.Lock()
			p.updating = false
			if !s.closed && s.peers[id] == p && p.ctx.Err() == nil && s.agentRelease.Version != entry.offer.Version {
				// The published version changed while this transfer was in progress.
				s.selectAgentRelease(id, p)
			}
			s.mu.Unlock()
			if p.ctx.Err() == nil {
				log.Printf("agent %s update %s: %v", id, entry.offer.Version, err)
			}
			return
		}
		p.conn.Close()
	})
}

func (s *Server) downloadAgentRelease(ctx context.Context, entry *cachedRelease) {
	data, err := s.config.releaseSource.Download(ctx, entry.url, entry.offer)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return
	}
	if err != nil {
		if s.releaseCache[entry.offer.Target] == entry {
			delete(s.releaseCache, entry.offer.Target)
		}
		log.Printf("agent download %s (%s): %v", entry.offer.Version, entry.offer.Target, err)
	}
	entry.data = data
	for id, p := range s.peers {
		if p.pendingRelease == entry {
			if err != nil {
				p.pendingRelease = nil
			} else {
				s.deliverAgentRelease(id, p)
			}
		}
	}
}

func (s *Server) pushRelease(id string, p *peer, entry *cachedRelease) error {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Minute)
	defer cancel()
	stream, err := s.openPeerStream(ctx, id, protocol.Message{Purpose: "release", Release: &entry.offer}, p)
	if err != nil {
		return err
	}
	defer stream.Close()
	if _, err = stream.Write(entry.data); err != nil {
		return err
	}
	if err = stream.CloseWrite(); err != nil {
		return err
	}
	var reply protocol.Message
	if err = protocol.ReadFrameJSON(stream, &reply); err != nil {
		return err
	}
	if reply.Type == "error" {
		return fmt.Errorf("install: %s", reply.Error)
	}
	if reply.Type != "release_installed" {
		return fmt.Errorf("unexpected installation reply %q", reply.Type)
	}
	log.Printf("agent %s installed %s; waiting for reconnect", id, entry.offer.Version)
	return nil
}

var errManualManifest = errors.New("cannot read the release manifest")
var errManualBinary = errors.New("cannot read or verify the release binary")

// A nil binary means the installed version is already at or above this release.
func manualRelease(ctx context.Context, source *release.Source, product, current, target string) (string, release.Offer, []byte, error) {
	var offer release.Offer
	if !release.StableVersion(current) || target == "" {
		return "", offer, nil, errors.New("expected a stable installed version and a build target")
	}
	manifest, err := source.Fetch(ctx)
	if err != nil {
		return "", offer, nil, fmt.Errorf("%w: %w", errManualManifest, err)
	}
	component := manifest.Server
	if product == "agent" {
		component = manifest.Agent
	}
	asset, ok := component.Assets[target]
	if !ok {
		return "", offer, nil, fmt.Errorf("release %s has no %s binary for %s", component.Version, product, target)
	}
	if !component.Available(current, target) {
		return component.Version, offer, nil, nil
	}
	offer = component.Offer(product, target)
	if err := offer.Verify(product, current, target); err != nil {
		return "", offer, nil, err
	}
	data, err := source.Download(ctx, asset.URL, offer)
	if err != nil {
		return "", offer, nil, fmt.Errorf("%w: %w", errManualBinary, err)
	}
	return component.Version, offer, data, ctx.Err()
}

func (s *Server) serveManualAgentUpdate(ctx context.Context, conn net.Conn, h protocol.NativeHello) {
	if !validKey(h.Token) || h.Info == nil {
		nativeProblem(conn, "denied", errIdentity)
		return
	}
	var id string
	err := s.store.db.QueryRowContext(ctx, approvedTokenNode, hash(h.Token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && h.NodeID != "" && h.NodeID != id) {
		nativeProblem(conn, "denied", errIdentity)
		return
	}
	if err != nil {
		nativeProblem(conn, "internal", err)
		return
	}
	if s.config.releaseSource == nil {
		nativeProblem(conn, "unavailable", errors.New("server has no configured release source"))
		return
	}
	latest, offer, data, err := manualRelease(ctx, s.config.releaseSource, "agent", h.Info.AgentVersion, h.Info.UpdateTarget)
	if err != nil {
		// Detailed source errors can contain private filesystem paths or hostnames.
		switch {
		case errors.Is(err, errManualManifest):
			log.Printf("manual update for node %s: %v", id, err)
			err = errManualManifest
		case errors.Is(err, errManualBinary):
			log.Printf("manual update for node %s: %v", id, err)
			err = errManualBinary
		}
		nativeProblem(conn, "unavailable", err)
		return
	}
	session := protocol.NewNativeSession(conn)
	if data == nil {
		writeControl(ctx, session, protocol.Message{Type: "release_current", AgentVersion: latest})
		return
	}
	reply := protocol.Message{Type: "release_offer", Release: &offer, Size: int64(len(data))}
	if err := writeControl(ctx, session, reply); err != nil {
		return
	}
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Minute)); err != nil {
		return
	}
	if _, err := io.CopyN(conn, bytes.NewReader(data), reply.Size); err != nil && ctx.Err() == nil {
		log.Printf("manual update transfer for node %s: %v", id, err)
	}
}
