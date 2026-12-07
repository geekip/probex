//go:build unix

package release

import (
	"os"
	"strconv"
	"syscall"
)

func cacheUserID() (string, error) { return strconv.Itoa(os.Geteuid()), nil }

func privateCacheDirectory(_ string, info os.FileInfo, _ string) bool {
	stat := info.Sys().(*syscall.Stat_t)
	return uint64(stat.Uid) == uint64(os.Geteuid()) && info.Mode().Perm() == 0700
}
