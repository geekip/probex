package server

import (
	"testing"
)

func TestLocalManagementEndpoint(t *testing.T) {
	for _, endpoint := range []string{"tcp://localhost:17892", "tls://127.0.0.1:17892", "tls://[::1]:17892"} {
		if !localManagement(endpoint) {
			t.Fatal("loopback token unavailable", endpoint)
		}
	}
	for _, endpoint := range []string{"tls://probex.example.com:17892", "tcp://127.0.0.1.example.com:17892", "tls://10.0.0.2:17892"} {
		if localManagement(endpoint) {
			t.Fatal("remote address selected local token", endpoint)
		}
	}
}
