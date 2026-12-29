package executor

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Probe only a fresh, empty child. No process is moved or signalled and
// an existing attempt's group is never used, even during startup recovery.
func checkDelegation(path string) (err error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Stat("cgroup.controllers"); err != nil {
		return err
	}
	name := "probe-" + rand.Text()
	if err := root.Mkdir(name, 0700); err != nil {
		return fmt.Errorf("create probe group: %w", err)
	}
	defer func() {
		if cleanup := root.Remove(name); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("remove probe group: %w", cleanup))
		}
	}()
	for _, control := range []struct {
		name string
		mode int
	}{
		{"cgroup.procs", os.O_WRONLY},
		{"cgroup.events", os.O_RDONLY},
		{"cgroup.kill", os.O_WRONLY},
	} {
		file, err := root.OpenFile(filepath.Join(name, control.name), control.mode, 0)
		if err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return nil
}
