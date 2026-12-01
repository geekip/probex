package server

import (
	"errors"
	"path/filepath"
	"testing"

	"probex/internal/protocol"
)

func TestBuiltInNodeNameUpgrade(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "first enable"
		if existing {
			name = "existing duplicate"
		}
		t.Run(name, func(t *testing.T) {
			store, err := OpenStore(filepath.Join(t.TempDir(), "nodes.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if existing {
				if err := store.ensureLocalNode(); err != nil {
					t.Fatal(err)
				}
				// An older server allowed renaming the local node to an occupied name.
				if err := store.updateNode(protocol.LocalNodeID, func(n *protocol.Node) { n.Name = "custom" }); err != nil {
					t.Fatal(err)
				}
				if _, err := store.registerNode("custom", hash("custom"), protocol.Info{}, true, true); !errors.Is(err, errNameExists) {
					t.Fatal("Agent registration used the stored built-in name", err)
				}
			}
			if _, err := store.registerNode(localNodeName, hash("reserved"), protocol.Info{}, true, true); !errors.Is(err, errNameExists) {
				t.Fatal("Agent registration used the reserved built-in name", err)
			}
			var legacy []nodeRow
			for _, name := range []string{localNodeName, localNodeName + "-1", "custom"} {
				node, err := store.registerNode(name+"-remote", hash(name), protocol.Info{}, true, true)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.db.Exec(`UPDATE nodes SET name=?,body=json_set(body,'$.name',?) WHERE id=?`, name, name, node.ID); err != nil {
					t.Fatal(err)
				}
				node.Name = name
				legacy = append(legacy, node)
			}
			for range 2 {
				if err := store.ensureLocalNode(); err != nil {
					t.Fatal(err)
				}
				builtIn, err := store.node(protocol.LocalNodeID)
				if err != nil || builtIn.Name != localNodeName+"-2" {
					t.Fatalf("built-in node = %+v (%v)", builtIn, err)
				}
				for _, remote := range legacy {
					got, err := store.registerNode(remote.Name, remote.KeyHash, protocol.Info{}, true, true)
					if err != nil || got.ID != remote.ID || got.Name != remote.Name {
						t.Fatalf("remote identity changed: got %+v, want %+v (%v)", got, remote, err)
					}
				}
			}
		})
	}
}
