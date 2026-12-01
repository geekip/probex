package files

import (
	"strings"

	"golang.org/x/sys/windows"
)

func extendedPath(path string) string {
	if strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC\` + path[2:]
	}
	return `\\?\` + path
}

func renameExclusive(from, to string) error {
	source, err := windows.UTF16PtrFromString(extendedPath(from))
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(extendedPath(to))
	if err != nil {
		return err
	}
	return windows.MoveFile(source, target)
}
