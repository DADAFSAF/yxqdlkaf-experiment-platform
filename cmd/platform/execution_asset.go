package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func verifyExecutionAsset(path, digest string, limit int64, dst io.Writer) (int64, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("expected absolute deployment path for tool asset")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return 0, errors.New("invalid tool asset")
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, dst), io.LimitReader(f, limit+1))
	if err != nil || n != info.Size() || hex.EncodeToString(h.Sum(nil)) != digest {
		return 0, errors.New("tool asset differs from deployment digest")
	}
	return n, nil
}
