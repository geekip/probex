package protocol

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestCapabilityOperationMappingAndWireDefaults(t *testing.T) {
	var legacy Info
	if err := json.Unmarshal([]byte(`{"hostname":"old-node"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"terminal", "exec", "file", "tcp", "udp", "release"} {
		if !legacy.Capabilities.Allows(operation) {
			t.Errorf("Agent without capability metadata blocked %s", operation)
		}
	}

	for _, capability := range []struct {
		enabled AgentCapabilities
		allows  map[string]bool
	}{
		{AgentCapabilities{Terminal: true}, map[string]bool{"terminal": true}},
		{AgentCapabilities{Command: true}, map[string]bool{"exec": true}},
		{AgentCapabilities{FileManager: true}, map[string]bool{"file": true}},
		{AgentCapabilities{Forward: true}, map[string]bool{"tcp": true, "udp": true}},
	} {
		for _, operation := range []string{"terminal", "exec", "file", "tcp", "udp"} {
			if got := capability.enabled.Allows(operation); got != capability.allows[operation] {
				t.Errorf("%+v allows %s = %t", capability.enabled, operation, got)
			}
		}
	}
	none := &AgentCapabilities{}
	if !none.Allows("release") {
		t.Fatal("release stream depends on an unrelated capability")
	}
	raw, err := json.Marshal(Info{Capabilities: none})
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Capabilities map[string]bool `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(wire.Capabilities, map[string]bool{"terminal": false, "command": false, "file_manager": false, "forward": false}) {
		t.Fatalf("explicitly disabled capabilities missing: %v", wire.Capabilities)
	}
}
