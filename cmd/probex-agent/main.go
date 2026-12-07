package main

import (
	"errors"
	"fmt"
	"os"
	"probex/internal/agent"
	"probex/internal/protocol"
	"probex/internal/release"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "-v" || os.Args[1] == "--version") {
		fmt.Println(release.VersionLabel("agent", os.Args[0]), protocol.Version)
		return
	}
	if err := agent.Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, release.ErrSupervisorRestart) {
			os.Exit(release.SupervisorExitCode)
		}
		os.Exit(1)
	}
}
