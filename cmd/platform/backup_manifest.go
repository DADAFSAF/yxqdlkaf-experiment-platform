package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

func validBackupDigest(s string) bool {
	raw, err := hex.DecodeString(s)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == s
}

func validBackupFields(parent string, keys map[string]bool) bool {
	return parent != "versions" || keys["size_bytes"] && keys["retained"]
}

func validBackupInterval(snapshot, completed time.Time) bool {
	return !snapshot.IsZero() && !completed.IsZero() && !completed.Before(snapshot)
}

// Both --verify-backup and isolated startup must validate entries whose
// bytes will never be opened. The export orders IDs by C collation and
// versions numerically. Requiring that order also rejects duplicate refs.
func (m backupManifest) validate(ctx context.Context) error {
	if m.Platform != backupFormat || !instance.ValidPointID(m.Point) || !common.ValidIdentifier(m.Generation) ||
		m.Versions == nil || !validBackupInterval(m.At, m.Completed) || m.Schema == "" || m.Database == "" ||
		!validBackupDigest(m.IndexSHA256) || m.Dump.SizeBytes <= 0 || !validBackupDigest(m.Dump.SHA256) {
		return errors.New("invalid backup manifest")
	}
	total := m.Dump.SizeBytes
	keys := make(map[string]bool, len(m.Versions))
	var id string
	var version int64
	for _, v := range m.Versions {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := strconv.ParseInt(v.File.Version, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != v.File.Version || !v.File.Valid() ||
			v.File.ID < id || v.File.ID == id && n <= version ||
			keys[v.Key] || !v.Body().Valid() || !v.ValidOmission() {
			return errors.New("invalid or conflicting backup file entry")
		}
		keys[v.Key] = true
		id, version = v.File.ID, n
		if v.Omitted == "" {
			if v.SizeBytes > math.MaxInt64-total {
				return errors.New("backup payload too large")
			}
			total += v.SizeBytes
		}
	}
	return ctx.Err()
}
