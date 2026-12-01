//go:build linux || darwin

package files

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func readPermissions(ctx context.Context, path string, info fs.FileInfo) (permissions, error) {
	stat := info.Sys().(*syscall.Stat_t)
	mode := uint16(stat.Mode & 07777)
	p := permissions{
		User:  permissionPrincipal{ID: strconv.FormatUint(uint64(stat.Uid), 10)},
		Group: permissionPrincipal{ID: strconv.FormatUint(uint64(stat.Gid), 10)},
		Mode:  &mode, Directory: info.IsDir(), Editable: info.Mode()&os.ModeSymlink == 0,
	}
	var err error
	p.Users, err = permissionAccounts(ctx, false)
	if err != nil {
		return p, err
	}
	p.Groups, err = permissionAccounts(ctx, true)
	if err != nil {
		return p, err
	}
	for _, account := range p.Users {
		if p.User.ID == account.ID {
			p.User = account
			break
		}
	}
	for _, account := range p.Groups {
		if p.Group.ID == account.ID {
			p.Group = account
			break
		}
	}
	return p, nil
}

func permissionID(ctx context.Context, name string, group bool) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return -1, nil
	}
	if id, err := strconv.ParseUint(name, 10, 32); err == nil {
		if id < 1<<32-1 {
			return int(id), nil
		}
		return -1, &Failure{Code: "invalid_request", Message: fmt.Sprintf("invalid account ID %q", name), Reason: "invalid_account_id", Args: []string{name}}
	}
	accounts, err := permissionAccounts(ctx, group)
	if err != nil {
		return -1, err
	}
	for _, account := range accounts {
		if name == account.Name {
			id, err := strconv.ParseUint(account.ID, 10, 32)
			return int(id), err
		}
	}
	// NSS or directory service accounts can be resolvable without being listed.
	var id string
	if group {
		if account, err := user.LookupGroup(name); err == nil {
			id = account.Gid
		}
	} else if account, err := user.Lookup(name); err == nil {
		id = account.Uid
	}
	if value, err := strconv.ParseUint(id, 10, 32); err == nil && value < 1<<32-1 {
		return int(value), nil
	}
	kind := "user"
	if group {
		kind = "group"
	}
	return -1, &Failure{Code: "invalid_request", Message: fmt.Sprintf("unknown %s %q", kind, name), Reason: "unknown_" + kind, Args: []string{name}}
}

func verifyPermissionMode(requested, actual uint16) error {
	if actual &= 07777; actual != requested {
		return &Failure{Code: "permission_denied", Message: fmt.Sprintf("requested mode %04o, filesystem retained %04o", requested, actual), Reason: "mode_retained", Args: []string{fmt.Sprintf("%04o", requested), fmt.Sprintf("%04o", actual)}}
	}
	return nil
}

func writePermissions(ctx context.Context, path string, edit PermissionEdit, recursive bool) (bool, error) {
	if edit.Mode != nil && *edit.Mode > 07777 {
		return false, failure("invalid_request", "invalid permission mode")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, failure("unsupported", "symbolic link permissions are read-only")
	}
	if recursive && (!info.IsDir() || edit.Mode == nil) {
		return false, failure("invalid_request", "recursive mode changes require a directory and a mode")
	}
	uid, err := permissionID(ctx, edit.User, false)
	if err != nil {
		return false, err
	}
	gid, err := permissionID(ctx, edit.Group, true)
	if err != nil {
		return false, err
	}
	changed := false
	if recursive {
		if err := chmodChildren(ctx, unix.AT_FDCWD, path, path, *edit.Mode, &changed); err != nil {
			return changed, err
		}
	}
	if err := ctx.Err(); err != nil {
		return changed, err
	}
	err = applyPermissionAt(unix.AT_FDCWD, path, uid, gid, edit.Mode, &changed)
	if err != nil {
		err = &os.PathError{Op: "set permissions", Path: path, Err: err}
	}
	return changed, err
}

// Change directory modes after walking their children so removal of search
// permission cannot interrupt the traversal.
func chmodChildren(ctx context.Context, parent int, name, path string, mode uint16, changed *bool) error {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open directory", Path: path, Err: err}
	}
	dir := os.NewFile(uintptr(fd), path)
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			child := filepath.Join(path, entry.Name())
			if entry.IsDir() {
				if err := chmodChildren(ctx, fd, entry.Name(), child, mode, changed); err != nil {
					return err
				}
			} else if !entry.Type().IsRegular() {
				continue
			}
			if err := applyPermissionAt(fd, entry.Name(), -1, -1, &mode, changed); err != nil {
				return &os.PathError{Op: "set permissions", Path: child, Err: err}
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
