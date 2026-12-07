package release

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAvailable(t *testing.T) {
	component := Component{Version: "1.0.10", Assets: map[string]Asset{"linux-mipsle-softfloat": {}}}
	for _, tt := range []struct {
		current, target string
		want            bool
	}{
		{"1.0.9", "linux-mipsle-softfloat", true},
		{"1.0.10", "linux-mipsle-softfloat", false},
		{"1.0.11", "linux-mipsle-softfloat", false},
		{"1.0.9", "linux-mipsle", false},
		{"", "linux-mipsle-softfloat", false},
	} {
		if component.Available(tt.current, tt.target) != tt.want {
			t.Errorf("Available(%q, %q): want %t", tt.current, tt.target, tt.want)
		}
	}
}

func TestFetch(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/channel/release.json" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"agent":{"version":"1.0.0","assets":{"linux-mipsle-softfloat":{"url":"agent"}}},"server":{"version":"1.1.0","assets":{"linux-amd64":{"url":"server"}}}}`))
	}))
	defer host.Close()
	source, err := NewSource("url", host.URL+"/channel", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := source.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Agent.Assets["linux-mipsle-softfloat"].URL == "" || m.Server.Assets["linux-amd64"].URL == "" {
		t.Fatal("missing published release target")
	}
	source.root = host.URL + "/missing"
	if _, err := source.Fetch(context.Background()); err == nil {
		t.Fatal("accepted HTTP 404")
	}
}

func TestRejectInvalidComponent(t *testing.T) {
	for _, tt := range []struct{ version, url, sum string }{
		{"1.0", "https://releases.example/agent", ""},
		{"1.0.0-alpha", "https://releases.example/agent", ""},
		{"1.0.0", "/agent", ""},
		{"1.0.0", "https://releases.example/agent", "abc"},
	} {
		c := Component{Version: tt.version, Assets: map[string]Asset{"linux-amd64": {URL: tt.url, SHA256: tt.sum}}}
		if err := c.validate(&Source{kind: "url"}); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
