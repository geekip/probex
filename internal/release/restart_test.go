package release

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLaunchExecutablePreservesRuntime(t *testing.T) {
	const stage = "PROBEX_TEST_UPDATE_PROCESS"
	const run = "-test.run=^TestLaunchExecutablePreservesRuntime$"
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	switch os.Getenv(stage) {
	case "original":
		if err := os.Setenv(stage, "replacement"); err != nil {
			t.Fatal(err)
		}
		if err := launchExecutable(path, []string{run, "--", "a path with spaces"}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0) // Windows has started the replacement process.
	case "replacement":
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(input)) != "inherited input" || os.Args[len(os.Args)-1] != "a path with spaces" {
			t.Fatal("replacement lost stdin or argument boundaries")
		}
		if _, err := os.Stat("working-directory-marker"); err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(os.Stdout, os.Getpid())
		os.Exit(0)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "working-directory-marker"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, run)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), stage+"=original")
	cmd.Stdin = strings.NewReader("inherited input")
	cmd.WaitDelay = 5 * time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("handoff: %v, output: %s", err, output)
	}
	pid, err := strconv.Atoi(string(output))
	if err != nil || (pid == cmd.Process.Pid) != (runtime.GOOS != "windows") {
		t.Fatalf("unexpected replacement PID %q for original PID %d", output, cmd.Process.Pid)
	}
}
