package main

import (
	"os"
	"syscall"
)

// The caller checks the opened descriptor. A FIFO must not stall the
// maintenance or release command before it can perform that check.
func openDeploymentInput(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
