// Package instance owns the operating-system lock for a platform state directory.
package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrAlreadyHeld means another process owns the instance lock.
var ErrAlreadyHeld = errors.New("platform instance lock already held")

// Lock owns the exclusive instance lock until Close or process exit.
type Lock struct{ file *os.File }

// TryLock acquires the fixed instance lock in the configured state directory.
// It does not remove the lock file on failure or close.
func TryLock(stateDir string) (*Lock, error) {
	if stateDir == "" {
		return nil, errors.New("platform state directory is required")
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, fmt.Errorf("prepare platform state directory: %w", err)
	}
	file, err := openLock(filepath.Join(stateDir, "instance.lock"))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.Join(errors.New("instance lock requires a regular file"), err)
	}
	if err := lockFile(file); err != nil {
		file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

// Close releases the operating-system lock but leaves the shared filename in place.
func (l *Lock) Close() error { return l.file.Close() }
