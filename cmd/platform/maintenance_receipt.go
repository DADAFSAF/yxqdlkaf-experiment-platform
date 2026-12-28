package main

import (
	"path/filepath"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

type backupReceipt struct {
	Status         string    `json:"status"`
	Platform       string    `json:"platform"`
	Database       string    `json:"database"`
	Point          string    `json:"point_id"`
	Directory      string    `json:"directory"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	SnapshotAt     time.Time `json:"snapshot_at"`
	CompletedAt    time.Time `json:"completed_at"`
	PayloadBytes   int64     `json:"payload_bytes"`
	Versions       int       `json:"versions"`
}

// Missing counters must not look like a successful run with no work.
// A valid receipt identifies the point for subsequent independent verification.
func validMaintenanceReceipt(action string, body []byte) bool {
	switch action {
	case "cleanup":
		r := cleanupReport{Expired: -1, Deferred: -1, Failed: -1}
		return decodeDeploymentJSON(body, &r) == nil && r.Complete && r.Expired >= 0 && r.Deferred >= 0 && r.Failed == 0
	case "backup":
		r := backupReceipt{Versions: -1}
		if decodeDeploymentJSON(body, &r) != nil || r.Status != "complete" || r.Platform != backupFormat ||
			r.Database == "" || r.Directory == "" || !instance.ValidPointID(r.Point) || filepath.Base(r.Directory) != r.Point ||
			!validBackupInterval(r.SnapshotAt, r.CompletedAt) || r.PayloadBytes <= 0 || r.Versions < 0 {
			return false
		}
		return validBackupDigest(r.ManifestSHA256)
	default:
		return false
	}
}
