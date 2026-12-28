package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
)

const manifestName = "manifest.json"

// Only external readers require publication. The writer verifies its own
// staging directory before renaming it to publish the point.
func publishedBackupRoot(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(filepath.Base(root), ".partial-") {
		return "", errors.New("cannot use an unpublished backup directory")
	}
	return root, nil
}

func writeManifest(dir string, m backupManifest) (string, error) {
	f, err := os.OpenFile(filepath.Join(dir, manifestName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	err = json.NewEncoder(io.MultiWriter(f, hash)).Encode(m)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func openBackupFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("invalid backup file type")
	}
	f, err := openDeploymentInput(path)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errors.Join(errors.New("backup file changed"), err, f.Close())
	}
	return f, nil
}

func readManifest(ctx context.Context, dir, digest string) (m backupManifest, err error) {
	if !validBackupDigest(digest) {
		return m, errors.New("expected a SHA-256 manifest digest")
	}
	f, err := openBackupFile(filepath.Join(dir, manifestName))
	if err != nil {
		return m, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	// Scan the structure without retaining an extra copy of a large manifest.
	// Authenticate both reads against the same independently recorded digest.
	hash := sha256.New()
	reader := io.TeeReader(backupReader{ctx, f}, hash)
	if !uniqueDeploymentObject(reader, validBackupFields) {
		return m, errors.Join(errors.New("invalid or ambiguous backup manifest"), ctx.Err())
	}
	if digest != hex.EncodeToString(hash.Sum(nil)) {
		return m, errors.New("backup manifest checksum mismatch")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return m, err
	}
	hash.Reset()
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&m); err != nil {
		return m, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return m, errors.New("invalid backup manifest")
	}
	if digest != hex.EncodeToString(hash.Sum(nil)) {
		return m, errors.New("backup manifest checksum mismatch")
	}
	return m, m.validate(ctx)
}

type backupReader struct {
	ctx context.Context
	r   io.Reader
}

func (r backupReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func verifyPoint(ctx context.Context, dir, digest, expectedPoint string) (m backupManifest, err error) {
	m, err = readManifest(ctx, dir, digest)
	if err != nil {
		return m, err
	}
	if m.Point != expectedPoint {
		return m, errors.New("backup point ID mismatch")
	}
	f, err := openBackupFile(filepath.Join(dir, "database.dump"))
	if err != nil {
		return m, err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, backupReader{ctx, f})
	if err = errors.Join(err, f.Close()); err != nil {
		return m, err
	}
	if n == 0 || n != m.Dump.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != m.Dump.SHA256 {
		return m, errors.New("database dump checksum mismatch")
	}
	volume, err := artifact.OpenReadOnlyVolume(dir)
	if err != nil {
		return m, err
	}
	defer func() { err = errors.Join(err, volume.Close()) }()
	for _, v := range m.Versions {
		if v.Omitted != "" {
			continue
		}
		reader, e := volume.OpenVerified(ctx, v.Body())
		if e != nil {
			return m, fmt.Errorf("verify backup artifact %s/%s: %w", v.File.ID, v.File.Version, e)
		}
		if e = reader.Close(); e != nil {
			return m, e
		}
	}
	return m, ctx.Err()
}
