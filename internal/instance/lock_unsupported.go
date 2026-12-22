//go:build !linux && !windows

package instance

import (
	"errors"
	"os"
)

func openLock(string) (*os.File, error) {
	return nil, errors.New("platform instance locking is unsupported on this operating system")
}
func lockFile(*os.File) error {
	return errors.New("platform instance locking is unsupported on this operating system")
}
