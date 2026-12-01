package server

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
)

func programDirectory() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(path), nil
}

func booleanArgs(args []string) []string {
	result := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-allow-registration", "--allow-registration", "-auto-approve", "--auto-approve", "-enable-agent", "--enable-agent", "-enable-web", "--enable-web":
			if i+1 < len(args) && (args[i+1] == "false" || args[i+1] == "true") {
				arg += "=" + args[i+1]
				i++
			}
		}
		result = append(result, arg)
	}
	return result
}

func localManagement(base string) bool {
	u, err := url.Parse(base)
	return err == nil && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}
