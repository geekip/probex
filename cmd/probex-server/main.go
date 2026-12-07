package main

import (
	"errors"
	"fmt"
	"os"
	"probex/internal/protocol"
	"probex/internal/release"
	"probex/internal/server"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "-v" || os.Args[1] == "--version") {
		fmt.Println(release.VersionLabel("server", os.Args[0]), protocol.Version)
		return
	}
	args := os.Args[1:]
	err := server.Main(args)
	if errors.Is(err, release.ErrRestart) {
		err = release.Restart(args, server.Main)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, release.ErrSupervisorRestart) {
			os.Exit(release.SupervisorExitCode)
		}
		var exit *protocol.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.Code)
		}
		os.Exit(1)
	}
}
