//go:build !linux

package main

import (
	"errors"
	"os"
)

func openDeploymentInput(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("deployment input must be a regular file")
	}
	return os.Open(path)
}
