package instance

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func openLock(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, fmt.Errorf("open platform instance lock: %w", err)
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		syscall.CloseHandle(handle)
		return nil, errors.Join(errors.New("instance lock cannot be a reparse point"), err)
	}
	return os.NewFile(uintptr(handle), path), nil
}

func lockFile(file *os.File) error {
	const (
		failImmediately               = 1
		exclusive                     = 2
		lockViolation   syscall.Errno = 33
	)
	var offset syscall.Overlapped
	result, _, err := lockFileEx.Call(file.Fd(), failImmediately|exclusive, 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	if result != 0 {
		return nil
	}
	if errors.Is(err, lockViolation) {
		return ErrAlreadyHeld
	}
	return fmt.Errorf("acquire platform instance lock: %w", err)
}
