//go:build unix

package release

import (
	"os"
	"slices"
	"testing"
)

func TestRestartResumesPriorVersionAfterLaunchFailure(t *testing.T) {
	e := oldExecutable(t)
	original := running
	running = e
	t.Cleanup(func() { running = original })
	data := []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo probex 1.1.0\n")
	o := signedOffer(t, data)
	if err := Install(o, "agent", "1.0.0", o.Target, data); err != nil {
		t.Fatal(err)
	}
	// The version probe succeeded, but the OS can no longer run the installed file.
	if err := os.Chmod(e.path, 0600); err != nil {
		t.Fatal(err)
	}
	var resumed bool
	err := Restart([]string{"--config", "node.json"}, func(args []string) error {
		resumed = true
		if !slices.Equal(args, []string{"--config", "node.json", "--auto-update=false"}) {
			t.Errorf("resumed arguments = %q", args)
		}
		requireFile(t, e.path, []byte("old executable"))
		return nil
	})
	if err != nil || !resumed {
		t.Fatalf("resume after rollback: resumed %v, err %v", resumed, err)
	}
}
