package server

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"probex/internal/protocol"
	"probex/internal/tunnel"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Forward struct {
	disabled   bool
	ID         string    `json:"id"`
	NodeID     string    `json:"node_id"`
	NodeName   string    `json:"node_name"`
	Name       string    `json:"name"`
	Protocol   string    `json:"protocol"`
	ListenAddr string    `json:"listen_addr"`
	TargetHost string    `json:"target_host"`
	TargetPort int       `json:"target_port"`
	CreatedAt  time.Time `json:"created_at"`
	Status     string    `json:"status"`
	Error      string    `json:"error"`
}
type forwardRuntime struct {
	forwardSockets
	config      Forward
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	listenError string
	lastError   string
}
type forwardSockets struct {
	tcp *net.TCPListener
	udp *net.UDPConn
}

func validateForward(f *Forward) error {
	if f.Protocol == "" {
		f.Protocol = "tcp"
	}
	if f.Protocol != "tcp" && f.Protocol != "udp" && f.Protocol != "tcp+udp" {
		return fmt.Errorf("unsupported forwarding protocol %q", f.Protocol)
	}
	address, err := net.ResolveTCPAddr("tcp", f.ListenAddr)
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	if address.Port < 1 || address.Port > 65535 {
		return fmt.Errorf("listen port must be 1..65535")
	}
	f.ListenAddr = address.String()
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		f.Name = f.ListenAddr
	}
	if f.TargetHost == "" || strings.ContainsAny(f.TargetHost, "[]/ \t\r\n") || f.TargetPort < 1 || f.TargetPort > 65535 {
		return fmt.Errorf("invalid target host or port")
	}
	return nil
}

const forwardingDisabled = "port forwarding is disabled on this agent"

const forwardSelect = `SELECT CAST(forwards.id AS TEXT), CAST(node_id AS TEXT), nodes.name, forwards.name,
    protocol, listen_addr, target_host, target_port, created_at,
    coalesce(json_extract(nodes.body,'$.info.capabilities.forward'), 1) = 0
    FROM forwards JOIN nodes ON nodes.id=forwards.node_id `

func (s *Store) forwards(includeLocal bool, node string) ([]Forward, error) {
	query := forwardSelect + "WHERE (node_id != 0 OR ?)"
	args := []any{includeLocal}
	if node != "" {
		query += " AND node_id=?"
		args = append(args, node)
	}
	rows, err := s.db.Query(query+" ORDER BY forwards.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Forward{}
	for rows.Next() {
		var f Forward
		var stamp string
		if err := rows.Scan(&f.ID, &f.NodeID, &f.NodeName, &f.Name, &f.Protocol, &f.ListenAddr, &f.TargetHost, &f.TargetPort, &stamp, &f.disabled); err != nil {
			return nil, err
		}
		f.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, rows.Err()
}
func (s *Store) insertForward(f *Forward) error {
	f.CreatedAt = time.Now().UTC()
	r, err := s.db.Exec(`INSERT INTO forwards(node_id,name,protocol,listen_addr,target_host,target_port,created_at) VALUES(?,?,?,?,?,?,?)`, f.NodeID, f.Name, f.Protocol, f.ListenAddr, f.TargetHost, f.TargetPort, f.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	id, err := r.LastInsertId()
	f.ID = strconv.FormatInt(id, 10)
	return err
}
func (s *Store) deleteForward(id string) (string, error) {
	var node string
	err := s.db.QueryRow(`DELETE FROM forwards WHERE id=? RETURNING node_id`, id).Scan(&node)
	return node, err
}

func (s *Store) forward(id string) (Forward, error) {
	var f Forward
	var stamp string
	err := s.db.QueryRow(forwardSelect+"WHERE forwards.id=?", id).Scan(&f.ID, &f.NodeID, &f.NodeName, &f.Name, &f.Protocol, &f.ListenAddr, &f.TargetHost, &f.TargetPort, &stamp, &f.disabled)
	if err != nil {
		return f, err
	}
	f.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
	return f, err
}
func (s *Store) updateForward(f Forward) error {
	_, err := s.db.Exec(`UPDATE forwards SET name=?,protocol=?,listen_addr=?,target_host=?,target_port=? WHERE id=?`, f.Name, f.Protocol, f.ListenAddr, f.TargetHost, f.TargetPort, f.ID)
	return err
}
func (s *Store) forwardConflict(f Forward) (bool, error) {
	var conflict bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM forwards WHERE id<>? AND listen_addr=? AND (protocol=? OR protocol='tcp+udp' OR ?='tcp+udp'))`, f.ID, f.ListenAddr, f.Protocol, f.Protocol).Scan(&conflict)
	return conflict, err
}

// Acquire the actual listeners before saving. Keep sockets already owned by
// the mapping when its listen address is unchanged.
func listenForward(f Forward, sockets forwardSockets) (forwardSockets, error) {
	if f.Protocol == "tcp" {
		sockets.udp = nil
	}
	if f.Protocol == "udp" {
		sockets.tcp = nil
	}
	var openedUDP *net.UDPConn
	if f.Protocol != "tcp" && sockets.udp == nil {
		addr, err := net.ResolveUDPAddr("udp", f.ListenAddr)
		if err != nil {
			return forwardSockets{}, err
		}
		openedUDP, err = net.ListenUDP("udp", addr)
		if err != nil {
			return forwardSockets{}, err
		}
		sockets.udp = openedUDP
	}
	if f.Protocol != "udp" && sockets.tcp == nil {
		listener, err := net.Listen("tcp", f.ListenAddr)
		if err != nil {
			if openedUDP != nil {
				openedUDP.Close()
			}
			return forwardSockets{}, err
		}
		sockets.tcp = listener.(*net.TCPListener)
	}
	return sockets, nil
}

func (s *Server) startForward(f Forward, sockets forwardSockets, bindErr error) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &forwardRuntime{forwardSockets: sockets, config: f, ctx: ctx, cancel: cancel}
	s.forwards[f.ID] = run
	if bindErr != nil {
		run.listenError = bindErr.Error()
		log.Printf("forward %s (%q) %s %s: listen port unavailable: %v", f.ID, f.Name, f.Protocol, f.ListenAddr, bindErr)
		return
	}
	if run.udp != nil {
		s.startUDPForward(run)
	}
	if run.tcp == nil {
		return
	}
	run.wg.Add(1)
	go func() {
		defer run.wg.Done()
		for {
			conn, err := run.tcp.AcceptTCP()
			if err != nil {
				if ctx.Err() == nil {
					s.forwardsMu.Lock()
					run.listenError = err.Error()
					s.forwardsMu.Unlock()
					s.publishUpdate("forwards", run.config.NodeID, run.config.ID)
				}
				return
			}
			run.wg.Add(1)
			go func() { defer run.wg.Done(); s.forwardTCP(run, conn) }()
		}
	}()
}
func (s *Server) forwardTCP(run *forwardRuntime, conn *net.TCPConn) {
	defer conn.Close()
	stop := context.AfterFunc(run.ctx, func() { conn.Close() })
	defer stop()
	stream, err := s.openStream(run.ctx, run.config.NodeID, protocol.Message{Purpose: "tcp", Target: net.JoinHostPort(run.config.TargetHost, strconv.Itoa(run.config.TargetPort))})
	s.setForwardError(run, err)
	if err != nil {
		return
	}
	if err := tunnel.Bridge(run.ctx, stream, conn); err != nil && run.ctx.Err() == nil {
		log.Printf("forward %s: %v", run.config.ID, err)
	}
}
func (sockets forwardSockets) closeExcept(keep forwardSockets) {
	if sockets.udp != nil && sockets.udp != keep.udp {
		sockets.udp.Close()
	}
	if sockets.tcp != nil && sockets.tcp != keep.tcp {
		sockets.tcp.Close()
	}
}

func (r *forwardRuntime) stop(keep forwardSockets) {
	r.cancel()
	r.forwardSockets.closeExcept(keep)
	// Wake the old workers before handing their sockets to the new runtime.
	keepUDP := r.udp != nil && r.udp == keep.udp
	keepTCP := r.tcp != nil && r.tcp == keep.tcp
	if keepUDP {
		r.udp.SetReadDeadline(time.Now())
	}
	if keepTCP {
		r.tcp.SetDeadline(time.Now())
	}
	r.wg.Wait()
	if keepUDP {
		r.udp.SetReadDeadline(time.Time{})
	}
	if keepTCP {
		r.tcp.SetDeadline(time.Time{})
	}
}
func (s *Server) stopNodeForwards(nodeID string) {
	s.forwardsMu.Lock()
	var list []*forwardRuntime
	for id, r := range s.forwards {
		if nodeID == "" || r.config.NodeID == nodeID {
			list = append(list, r)
			delete(s.forwards, id)
		}
	}
	s.forwardsMu.Unlock()
	for _, r := range list {
		r.stop(forwardSockets{})
	}
}

// A disabled rule stays in SQLite so the same listener can resume when the
// Agent enables forwarding. Serialize listener changes with edits and removal.
func (s *Server) syncNodeForwards(node string) error {
	s.forwardOpsMu.Lock()
	defer s.forwardOpsMu.Unlock()
	if s.lifetime.Err() != nil {
		return nil
	}
	rules, err := s.store.forwards(s.config.LocalNode, node)
	if err != nil {
		return err
	}
	if len(rules) > 0 && rules[0].disabled {
		s.stopNodeForwards(node)
		return nil
	}
	s.forwardsMu.Lock()
	defer s.forwardsMu.Unlock()
	for _, f := range rules {
		if s.forwards[f.ID] == nil {
			sockets, err := listenForward(f, forwardSockets{})
			s.startForward(f, sockets, err)
		}
	}
	return nil
}
func (s *Server) forwardStatus(f Forward) Forward {
	s.mu.Lock()
	p := s.peers[f.NodeID]
	online := p != nil
	disabled := f.disabled || online && !p.capabilities.Allows("tcp")
	s.mu.Unlock()
	if disabled {
		f.Status, f.Error = "disabled", forwardingDisabled
		return f
	}
	r := s.forwards[f.ID]
	f.Status = "ready"
	if r == nil {
		f.Status = "stopped"
		return f
	}
	f.Error = r.lastError
	if f.Error != "" {
		f.Status = "target_error"
	}
	if !online {
		f.Status = "node_offline"
		f.Error = "node offline"
	}
	if r.listenError != "" {
		f.Status = "listen_error"
		f.Error = r.listenError
	}
	return f
}

func (s *Server) listForwards(node string) ([]Forward, error) {
	s.forwardsMu.Lock()
	defer s.forwardsMu.Unlock()
	list, err := s.store.forwards(s.config.LocalNode, node)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = s.forwardStatus(list[i])
	}
	return list, nil
}
func (s *Server) forwardWithStatus(node, id string) (Forward, error) {
	s.forwardsMu.Lock()
	defer s.forwardsMu.Unlock()
	f, err := s.store.forward(id)
	if err != nil {
		return f, err
	}
	if f.NodeID != node {
		return Forward{}, sql.ErrNoRows
	}
	return s.forwardStatus(f), nil
}
func (s *Server) saveForward(id string, f Forward) (Forward, error) {
	f.ID = id
	if err := validateForward(&f); err != nil {
		return Forward{}, operationError(400, "invalid_forward", err.Error())
	}
	s.forwardOpsMu.Lock()
	defer s.forwardOpsMu.Unlock()
	s.forwardsMu.Lock()
	defer s.forwardsMu.Unlock()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return Forward{}, operationError(503, "invalid_forward", "server stopping")
	}
	if id != "" {
		f.ID = id
		if !protocol.ValidNodeID(f.ID) {
			return Forward{}, operationError(400, "invalid_forward", "invalid forward ID")
		}
		previous, err := s.store.forward(f.ID)
		if err != nil {
			return Forward{}, err
		}
		if f.NodeID != "" && f.NodeID != previous.NodeID {
			return Forward{}, operationError(400, "invalid_forward", "cannot change forward node")
		}
		f.NodeID, f.CreatedAt = previous.NodeID, previous.CreatedAt
	}
	if !s.nodeEnabled(f.NodeID) {
		return Forward{}, operationError(http.StatusNotFound, "invalid_forward", "node not found")
	}
	n, err := s.store.node(f.NodeID)
	if err != nil {
		return Forward{}, err
	}
	if n.Admission != "approved" {
		return Forward{}, operationError(409, "invalid_forward", "node is not approved")
	}
	if !n.Info.Capabilities.Allows("tcp") {
		return Forward{}, operationError(403, "forward_disabled", forwardingDisabled)
	}
	f.NodeID, f.NodeName = n.ID, n.Name
	conflict, err := s.store.forwardConflict(f)
	if err != nil {
		return Forward{}, err
	}
	if conflict {
		return Forward{}, operationError(409, "forward_port_unavailable", "forward listen address already configured")
	}
	previous := s.forwards[f.ID]
	var keep forwardSockets
	if previous != nil && previous.config.ListenAddr == f.ListenAddr && previous.listenError == "" {
		keep = previous.forwardSockets
	}
	sockets, err := listenForward(f, keep)
	if err != nil {
		return Forward{}, operationError(409, "forward_port_unavailable", err.Error())
	}

	if id != "" {
		err = s.store.updateForward(f)

	} else {
		err = s.store.insertForward(&f)
	}
	if err != nil {
		sockets.closeExcept(keep)
		if isUniqueConstraint(err) {
			return Forward{}, operationError(409, "forward_port_unavailable", "forward listen address already configured")
		}
		return Forward{}, err
	}
	if previous != nil && previous.listenError == "" && previous.config.Protocol == f.Protocol && previous.config.ListenAddr == f.ListenAddr && previous.config.TargetHost == f.TargetHost && previous.config.TargetPort == f.TargetPort {
		s.publishUpdate("forwards", f.NodeID, f.ID)
		return s.forwardStatus(f), nil
	}
	delete(s.forwards, f.ID)
	s.forwardsMu.Unlock()
	if previous != nil {
		previous.stop(sockets)
	}
	s.forwardsMu.Lock()
	s.startForward(f, sockets, nil)
	s.publishUpdate("forwards", f.NodeID, f.ID)
	return s.forwardStatus(f), nil
}
func (s *Server) removeForward(id string) error {
	if !protocol.ValidNodeID(id) {
		return operationError(400, "invalid_forward", "invalid forward ID")
	}
	s.forwardOpsMu.Lock()
	defer s.forwardOpsMu.Unlock()
	s.forwardsMu.Lock()
	node, err := s.store.deleteForward(id)
	run := s.forwards[id]
	if err == nil {
		delete(s.forwards, id)
	}
	s.forwardsMu.Unlock()
	if err != nil {
		return err
	}
	if run != nil {
		run.stop(forwardSockets{})
	}
	s.publishUpdate("forwards", node, id)
	return nil
}
