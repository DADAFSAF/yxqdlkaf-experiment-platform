package instance

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func openLock(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open platform instance lock: %w", err)
	}
	return os.NewFile(uintptr(fd), path), nil
}

func lockFile(file *os.File) error {
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrAlreadyHeld
	}
	if err != nil {
		return fmt.Errorf("acquire platform instance lock: %w", err)
	}
	return nil
}
