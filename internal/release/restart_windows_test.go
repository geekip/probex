package release

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"
)

const windowsFixture = "PROBEX_TEST_WINDOWS_UPDATE"

// The copied test executable also serves as the new Agent for the version probe
// and normal restart. The PE loader permits a release marker after the image.
func TestMain(m *testing.M) {
	if os.Getenv(windowsFixture) == "1" {
		switch {
		case slices.Equal(os.Args[1:], []string{"--version"}):
			fmt.Println("probex 1.1.0")
			return
		case slices.Equal(os.Args[1:], []string{"--config", "node config.json"}):
			fmt.Print(os.Getpid())
			return
		}
	}
	os.Exit(m.Run())
}

func TestWindowsRunningExecutableHandoff(t *testing.T) {
	const marker = "Probex signed Windows test release"
	if os.Getenv(windowsFixture) == "1" {
		path, err := Executable()
		if err != nil {
			t.Fatal(err)
		}
		data := append(readWindowsExecutable(t, path), marker...)
		target := "windows-" + runtime.GOARCH
		o := signedOfferFor(t, data, target)
		if err := Install(o, "agent", "1.0.0", target, data); err != nil {
			t.Fatal(err)
		}
		if err := Restart([]string{"--config", "node config.json"}, func([]string) error {
			return fmt.Errorf("failed to launch the installed executable")
		}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}

	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	original := readWindowsExecutable(t, path)
	copyPath := filepath.Join(t.TempDir(), "probex agent.exe")
	if err := os.WriteFile(copyPath, original, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), copyPath, "-test.run=^TestWindowsRunningExecutableHandoff$")
	cmd.Env = append(os.Environ(), windowsFixture+"=1", "PROBEX_UPDATE_SUPERVISED=0")
	cmd.WaitDelay = 15 * time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running executable update: %v, output: %s", err, output)
	}
	pid, err := strconv.Atoi(string(output))
	if err != nil || pid == cmd.Process.Pid {
		t.Fatalf("replacement PID = %q, original PID = %d", output, cmd.Process.Pid)
	}
	if !bytes.Equal(readWindowsExecutable(t, copyPath), append(original, marker...)) {
		t.Fatal("installed executable differs from the signed release")
	}
	backup := filepath.Join(filepath.Dir(copyPath), ".probex agent.exe.old")
	if !bytes.Equal(readWindowsExecutable(t, backup), original) {
		t.Fatal("backup differs from the original executable")
	}
}

func readWindowsExecutable(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWindowsSupervisorOwnsRestart(t *testing.T) {
	t.Setenv("PROBEX_UPDATE_SUPERVISED", "1")
	if err := Restart([]string{"-test.run=^$"}, nil); !errors.Is(err, ErrSupervisorRestart) {
		t.Fatalf("expected a restart request to the Windows process manager, got %v", err)
	}
}
