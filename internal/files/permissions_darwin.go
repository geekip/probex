package files

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func permissionAccounts(ctx context.Context, group bool) ([]permissionPrincipal, error) {
	record, attribute := "/Users", "UniqueID"
	if group {
		record, attribute = "/Groups", "PrimaryGroupID"
	}
	data, err := exec.CommandContext(ctx, "/usr/bin/dscl", "/Search", "-list", record, attribute).Output()
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", record, err)
	}
	var accounts []permissionPrincipal
	for line := range strings.Lines(string(data)) {
		name, id, found := strings.Cut(strings.TrimSpace(line), " ")
		if !found {
			continue
		}
		id = strings.TrimSpace(id)
		value, err := strconv.ParseInt(id, 10, 64)
		if err == nil && value >= -1<<31 && value < 1<<32-1 && uint32(value) != ^uint32(0) {
			accounts = append(accounts, permissionPrincipal{ID: strconv.FormatUint(uint64(uint32(value)), 10), Name: name})
		}
	}
	return accounts, nil
}

func applyPermissionAt(parent int, name string, uid, gid int, mode *uint16, changed *bool) error {
	var stat unix.Stat_t
	if err := unix.Fstatat(parent, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT == unix.S_IFLNK {
		return failure("unsupported", "symbolic link permissions are read-only")
	}
	if uid != -1 || gid != -1 {
		if err := unix.Fchownat(parent, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		*changed = true
	}
	if mode != nil {
		if err := unix.Fchmodat(parent, name, uint32(*mode), unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		*changed = true
		if err := unix.Fstatat(parent, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		return verifyPermissionMode(*mode, stat.Mode)
	}
	return nil
}
