package release

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
)

// ErrRestart is returned by the running service after it installs an update.
var ErrRestart = errors.New("release installed, restart required")

// A Windows process manager can restart the original service on this exit code.
const SupervisorExitCode = 75

var ErrSupervisorRestart = errors.New("release installed, requesting restart from the Windows process manager")

// SupervisedRestart lets a Windows wrapper retain ownership of the service.
func SupervisedRestart() bool {
	return runtime.GOOS == "windows" && os.Getenv("PROBEX_UPDATE_SUPERVISED") == "1"
}

// Restart runs after the service has closed its connections and files. If the OS
// rejects the new image, resume the running version with its restored executable.
func Restart(args []string, resume func([]string) error) error {
	if SupervisedRestart() {
		return ErrSupervisorRestart
	}
	path, err := Executable()
	if err != nil {
		return err
	}
	if err := launchExecutable(path, args); err != nil {
		if rollbackErr := Rollback(); rollbackErr != nil {
			return fmt.Errorf("start installed release: %w; restore previous executable: %w", err, rollbackErr)
		}
		log.Printf("start installed release: %v; resuming previous version with automatic updates paused until restart", err)
		return resume(append(args, "--auto-update=false"))
	}
	return nil
}
