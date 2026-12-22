// Package python identifies the deployed libraries used by Python processes.
package python

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type libraryFile struct {
	info   fs.FileInfo
	digest string
}

// EnvironmentCache keeps only the last verified deployment tree, never file contents.
type EnvironmentCache struct {
	mu    sync.Mutex
	files map[string]libraryFile
}

// EnvironmentDigest covers the interpreter's standard library and the
// configured import directory. Deployment must keep both read-only during use.
func EnvironmentDigest(ctx context.Context, home, packages string) (string, error) {
	return new(EnvironmentCache).Digest(ctx, home, packages)
}

// Digest always checks the directory inventory, including additions and deletions.
func (cache *EnvironmentCache) Digest(ctx context.Context, home, packages string) (string, error) {
	if cache == nil {
		cache = new(EnvironmentCache)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	next := make(map[string]libraryFile, len(cache.files))
	if !filepath.IsAbs(home) || !filepath.IsAbs(packages) {
		return "", errors.New("absolute Python directories required")
	}
	lib := filepath.Join(home, "lib")
	entries, err := os.ReadDir(lib)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(packages); err != nil || !info.IsDir() {
		return "", errors.New("Python package directory not found")
	}
	roots := []string{packages}
	standard := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "python3") || strings.HasPrefix(e.Name(), "libpython3") {
			path := filepath.Join(lib, e.Name())
			if strings.HasPrefix(e.Name(), "python3") {
				info, err := os.Stat(path)
				standard = standard || err == nil && info.IsDir()
			}
			roots = append(roots, path)
		}
	}
	if !standard {
		return "", errors.New("Python standard library not found")
	}
	sum := sha256.New()
	for i, root := range roots {
		fmt.Fprintf(sum, "%d:%q\n", i, filepath.Base(root))
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
		err = filepath.WalkDir(resolved, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(resolved, path)
			if err != nil {
				return err
			}
			fmt.Fprintf(sum, "%q:", filepath.ToSlash(rel))
			if d.IsDir() {
				fmt.Fprintln(sum, "dir")
				return nil
			}
			if !d.Type().IsRegular() {
				return errors.New("Python dependency must be a regular file")
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if old := cache.files[path]; unchanged(old.info, info) {
				next[path] = old
				fmt.Fprintln(sum, old.digest)
				return nil
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			h := sha256.New()
			_, readErr := io.Copy(h, f)
			if err := errors.Join(readErr, f.Close()); err != nil {
				return err
			}
			value := fmt.Sprintf("%x", h.Sum(nil))
			next[path] = libraryFile{info: info, digest: value}
			fmt.Fprintln(sum, value)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	cache.files = next
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}
