//go:build !windows

package release

import (
	"os"
	"syscall"
)

func launchExecutable(path string, args []string) error {
	return syscall.Exec(path, append([]string{path}, args...), os.Environ())
}
