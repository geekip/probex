package files

import (
	"bufio"
	"context"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func permissionAccounts(ctx context.Context, group bool) ([]permissionPrincipal, error) {
	path := "/etc/passwd"
	if group {
		path = "/etc/group"
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var accounts []permissionPrincipal
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fields := strings.SplitN(scanner.Text(), ":", 4)
		if len(fields) < 3 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if id, err := strconv.ParseUint(fields[2], 10, 32); err == nil && id < 1<<32-1 {
			accounts = append(accounts, permissionPrincipal{ID: fields[2], Name: fields[0]})
		}
	}
	return accounts, scanner.Err()
}

func applyPermissionAt(parent int, name string, uid, gid int, mode *uint16, changed *bool) error {
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	// The proc descriptor path pins the target and works on kernels that
	// cannot fstat or chmod an O_PATH descriptor directly.
	path := "/proc/self/fd/" + strconv.Itoa(fd)
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT == unix.S_IFLNK {
		return failure("unsupported", "symbolic link permissions are read-only")
	}
	if uid != -1 || gid != -1 {
		if err := unix.Chown(path, uid, gid); err != nil {
			return err
		}
		*changed = true
	}
	if mode != nil {
		if err := unix.Chmod(path, uint32(*mode)); err != nil {
			return err
		}
		*changed = true
		if err := unix.Stat(path, &stat); err != nil {
			return err
		}
		return verifyPermissionMode(*mode, uint16(stat.Mode))
	}
	return nil
}
