//go:build linux || windows

package instance

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInstanceLockRetainsTheFileAndRejectsAnotherOwner(t *testing.T) {
	root := t.TempDir()
	lock, err := TryLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := TryLock(root); !errors.Is(err, ErrAlreadyHeld) {
		if second != nil {
			second.Close()
		}
		lock.Close()
		t.Fatalf("second owner got lock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "instance.lock")); err != nil {
		t.Fatalf("lock path was removed: %v", err)
	}
	next, err := TryLock(root)
	if err != nil {
		t.Fatalf("original file cannot be reacquired: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
