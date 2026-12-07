package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"probex/internal/filelock"

	"github.com/minio/selfupdate"
)

type executable struct {
	path     string
	original os.FileInfo

	mu        sync.Mutex
	installed os.FileInfo // only set when this process replaced the executable
}

func fileIdentity(path string) (os.FileInfo, error) {
	// Stat the handle to capture the Windows file ID before a later rename.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func openExecutable(path string) (*executable, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	info, err := fileIdentity(path)
	if err != nil {
		return nil, err
	}
	return &executable{path: path, original: info}, nil
}

// Capture the launch path before MinIO renames the running binary.
var running, executableErr = func() (*executable, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return openExecutable(path)
}()

func Executable() (string, error) {
	if executableErr != nil {
		return "", executableErr
	}
	return running.path, nil
}

func Install(o Offer, product, current, target string, data []byte) error {
	if executableErr != nil {
		return executableErr
	}
	return running.install(o, product, current, target, data)
}

func (e *executable) sibling(suffix string) string {
	return filepath.Join(filepath.Dir(e.path), "."+filepath.Base(e.path)+suffix)
}

func (e *executable) lock() (*os.File, error) {
	return filelock.Open(e.sibling(".update.lock"))
}

func fileHasDigest(path, digest string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest), nil
}

// MinIO opens .<binary>.new with O_TRUNC. Reserve that name with our own
// regular file so a stale symlink cannot redirect the write in a shared directory.
func (e *executable) reserveStaging() (os.FileInfo, error) {
	f, err := os.CreateTemp(filepath.Dir(e.path), ".probex-update-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	info, statErr := f.Stat()
	if err := errors.Join(statErr, f.Close()); err != nil {
		return nil, err
	}
	return info, os.Rename(f.Name(), e.sibling(".new"))
}

func (e *executable) install(o Offer, product, current, target string, data []byte) error {
	if err := o.Verify(product, current, target); err != nil {
		return err
	}
	if err := o.checkBinary(data); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	lock, err := e.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	info, err := fileIdentity(e.path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, e.original) {
		// Another instance sharing this binary may have installed this release.
		return e.checkInstalled(o)
	}

	staging, err := e.reserveStaging()
	if err != nil {
		return err
	}
	newPath := e.sibling(".new")
	defer os.Remove(newPath)
	opts := selfupdate.Options{TargetPath: e.path, OldSavePath: e.sibling(".old")}
	if err = selfupdate.PrepareAndCheckBinary(bytes.NewReader(data), opts); err != nil {
		return err
	}
	// Preserve even a read-only executable's permissions after staging its contents.
	if err = os.Chmod(newPath, info.Mode().Perm()); err != nil {
		return err
	}
	if err = selfupdate.CommitBinary(opts); err != nil {
		if rb := selfupdate.RollbackError(err); rb != nil {
			return fmt.Errorf("install: %w; restoring prior binary: %w", err, rb)
		}
		return err
	}
	e.installed = staging
	if err = e.checkInstalled(o); err != nil {
		return errors.Join(err, e.rollbackLocked())
	}
	return nil
}

// Published binaries use their component name. An in-place update keeps the
// installed filename and the version label expected by the previous installer.
func VersionLabel(product, path string) string {
	name := "probex-" + product
	base := strings.TrimSuffix(filepath.Base(path), ".exe")
	if base == name || strings.HasPrefix(base, name+"-") {
		return name
	}
	if product == "server" {
		return "probexd"
	}
	return "probex"
}

func (e *executable) checkInstalled(o Offer) error {
	matches, err := fileHasDigest(e.path, o.SHA256)
	if err != nil {
		return err
	}
	if !matches {
		return errors.New("executable on disk does not match signed release")
	}
	name := VersionLabel(o.Product, e.path)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, e.path, "--version").Output()
	if err != nil {
		return fmt.Errorf("run installed %s --version: %w", name, err)
	}
	if strings.TrimSpace(string(output)) != name+" "+o.Version {
		return fmt.Errorf("installed binary did not report %s %s", name, o.Version)
	}
	return nil
}

// Rollback restores the executable displaced by this process if launching the
// replacement fails. An instance that only observed a shared upgrade leaves it alone.
func Rollback() error {
	if executableErr != nil {
		return executableErr
	}
	e := running
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.installed == nil {
		return nil
	}
	lock, err := e.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return e.rollbackLocked()
}

func (e *executable) rollbackLocked() error {
	old := e.sibling(".old")
	backup, err := fileIdentity(old)
	if err != nil {
		return err
	}
	installed, err := fileIdentity(e.path)
	if err != nil {
		return err
	}
	if !os.SameFile(installed, e.installed) || !os.SameFile(backup, e.original) {
		return errors.New("cannot restore prior binary: executable or backup has changed")
	}
	if err := os.Rename(old, e.path); err != nil {
		return fmt.Errorf("restore prior binary: %w", err)
	}
	e.installed = nil
	return nil
}
