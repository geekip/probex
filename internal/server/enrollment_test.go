package server

import (
	"errors"
	"path/filepath"
	"probex/internal/protocol"
	"testing"
	"time"
)

func TestNodeTokenActivationExpiryAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodes.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pending := nodeRow{Node: protocol.Node{Name: "reserved"}}
	first, token := protocol.RandomID(), protocol.RandomID()
	if err := s.saveEnrollment(&pending, hash(first), time.Now().Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := s.saveEnrollment(&pending, hash(token), time.Now().Add(time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hello := protocol.NativeHello{Purpose: "agent", Token: first, Info: &protocol.Info{}}
	if _, err := s.authenticateToken(hello); err == nil {
		t.Fatal("superseded token activated the node")
	}
	hello.Token, hello.NodeID = token, "999"
	if _, err := s.authenticateToken(hello); err == nil {
		t.Fatal("token accepted for wrong node")
	}
	hello.NodeID = ""
	if id, err := s.authenticateToken(hello); err != nil || id != pending.ID {
		t.Fatal("first control admission failed", id, err)
	}
	bound, err := s.node(pending.ID)
	if err != nil || bound.Admission != "approved" || bound.KeyHash != hash(token) || bound.JoinedAt == nil || bound.KeyExpiresAt != nil {
		t.Fatal("first admission failed to persist token hash or clear its first-use deadline", err)
	}
	if err := s.saveEnrollment(&pending, hash(first), time.Now().Add(time.Hour), false); !errors.Is(err, errAdmission) {
		t.Fatal("active node accepted a pending-token reissue", err)
	}
	if id, err := s.authenticateToken(hello); err != nil || id != pending.ID {
		t.Fatal("original long-term token failed on reconnect", id, err)
	}
	reconnected, err := s.node(pending.ID)
	if err != nil || reconnected.JoinedAt == nil || !bound.JoinedAt.Equal(*reconnected.JoinedAt) {
		t.Fatal("reconnect changed initial join time", err)
	}
	expired := nodeRow{Node: protocol.Node{Name: "expired"}}
	hello.Token = protocol.RandomID()
	if err := s.saveEnrollment(&expired, hash(hello.Token), time.Now().Add(-time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.authenticateToken(hello); err == nil {
		t.Fatal("expired unused token accepted")
	}
	n, err := s.node(expired.ID)
	if err != nil || n.Admission != "expired" || n.JoinedAt != nil {
		t.Fatal("expired token changed node admission", err)
	}
	if err := s.deleteNode(pending.ID); err != nil {
		t.Fatal(err)
	}
	hello.Token = token
	if _, err := s.authenticateToken(hello); err == nil {
		t.Fatal("deleted node token accepted")
	}
}

func TestRenamePersistsNameAndUniqueIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rename.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	n := nodeRow{Node: protocol.Node{Name: "original", Admission: "approved", JoinMode: "key"}, KeyHash: hash("identity")}
	if err := s.insertNode(&n); err != nil {
		t.Fatal(err)
	}
	if err := s.updateNode(n.ID, func(node *protocol.Node) { node.Name = "renamed" }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.node(n.ID)
	if err != nil || got.Name != "renamed" || got.KeyHash != n.KeyHash {
		t.Fatal("rename or identity not persisted", got, err)
	}
	other := nodeRow{Node: protocol.Node{Name: "original", Admission: "approved", JoinMode: "key"}}
	if err := s.insertNode(&other); err != nil {
		t.Fatal("old name not released", err)
	}
	if err := s.updateNode(other.ID, func(node *protocol.Node) { node.Name = "renamed" }); err == nil {
		t.Fatal("duplicate name accepted")
	}
	other, err = s.node(other.ID)
	if err != nil || other.Name != "original" {
		t.Fatal("failed rename changed JSON", other, err)
	}
}

func TestTokenRegistrationRecoveryAndConsumption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registration.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	hello := protocol.NativeHello{Purpose: "register", Info: &protocol.Info{}, RegistrationID: protocol.RandomID()}
	n, issued, err := s.registerToken(hello, true, true)
	if err != nil || n.Admission != "approved" || issued == hello.RegistrationID || !validKey(issued) {
		t.Fatal("self-registration did not issue a node token", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The welcome was lost; only the original enrolling client can recover it.
	other := hello
	other.RegistrationID = protocol.RandomID()
	if _, _, err := s.registerToken(other, false, false); !errors.Is(err, errRegistrationClosed) {
		t.Fatal("another registration proof recovered the credential", err)
	}
	again, same, err := s.registerToken(hello, false, false)
	if err != nil || again.ID != n.ID || same != issued {
		t.Fatal("lost response cannot be resumed after server restart", err)
	}
	if _, err := s.authenticateToken(protocol.NativeHello{Info: &protocol.Info{}, Token: hello.RegistrationID}); !errors.Is(err, errIdentity) {
		t.Fatal("registration proof accepted on control channel", err)
	}
	if id, err := s.authenticateToken(protocol.NativeHello{Info: &protocol.Info{}, Token: issued}); err != nil || id != n.ID {
		t.Fatal("permanent credential rejected", err)
	}
	if _, _, err := s.registerToken(hello, false, false); !errors.Is(err, errRegistrationClosed) {
		t.Fatal("consumed proof was accepted after token acknowledgement", err)
	}
}

func TestTokenRegistrationMigratesOfflineReview(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "pending.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, approved := range []bool{false, true} {
		name := map[bool]string{false: "pending", true: "approved"}[approved]
		old := protocol.RandomID()
		n, err := s.registerNode(name, hash(old), protocol.Info{}, true, approved)
		if err != nil {
			t.Fatal(err)
		}
		hello := protocol.NativeHello{Name: name, RegistrationID: old, Info: &protocol.Info{}}
		next, token, err := s.registerToken(hello, false, false)
		if err != nil || next.ID != n.ID || next.Admission != n.Admission {
			t.Fatal("legacy request not recovered", err)
		}
		if (token == old) != approved {
			t.Fatal("pending proof and approved credential misclassified")
		}
	}
}
