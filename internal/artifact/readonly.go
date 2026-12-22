package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// ReadOnlyVolume exposes verified bytes from an isolated restored volume.
// Opening it never creates directories or changes the file store.
type ReadOnlyVolume struct{ store *LocalStore }

// OpenReadOnlyVolume opens a previously populated isolated artifact root.
func OpenReadOnlyVolume(path string) (*ReadOnlyVolume, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open restored artifact root: %w", err)
	}
	info, err := root.Lstat(objectsDir)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("inspect restored artifact directory: %w", err)
	}
	if !info.IsDir() {
		root.Close()
		return nil, errors.New("restored artifact objects path must be a directory")
	}
	return &ReadOnlyVolume{store: &LocalStore{root: root}}, nil
}

// OpenVerified checks the indexed body and returns the same open descriptor.
func (v *ReadOnlyVolume) OpenVerified(ctx context.Context, body Body) (io.ReadCloser, error) {
	return v.store.OpenVerified(ctx, body)
}

// Close releases the open root handle.
func (v *ReadOnlyVolume) Close() error { return v.store.Close() }
