package agent

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentHelpOptions(t *testing.T) {
	for _, option := range []string{"-h", "--help"} {
		if _, err := configPath([]string{"--config", "missing.json", option}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("%s: %v", option, err)
		}
		asPath, err := configPath([]string{"--config", option})
		if err != nil || filepath.Base(asPath) != option {
			t.Fatalf("--config %s parsed as %q: %v", option, asPath, err)
		}
	}
}

func TestAgentOnlyAcceptsConfigAtStartup(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if c, err := configPath(nil); err != nil || c != filepath.Join(filepath.Dir(executable), "config.json") {
		t.Fatal(c, err)
	}
	path := filepath.Join(t.TempDir(), "agent config.json")
	if c, err := configPath([]string{"--config", path}); err != nil || c != path {
		t.Fatal(c, err)
	}
	for _, args := range [][]string{{"connect"}, {"--ca", "unused"}, {"--server", "ws://local:123"}, {"--state", path}, {"--key", "unused"}, {"--auto-update=false"}, {"--rejoin"}, {"--config", ""}} {
		if _, err := configPath(args); err == nil {
			t.Fatal("accepted removed args", args)
		}
	}
}
