package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// BackupVersion records the immutable identity and the cleanup decision at snapshot time.
type BackupVersion struct {
	File         contract.Ref `json:"file"`
	Key          string       `json:"body_key"`
	SHA256       string       `json:"sha256"`
	SizeBytes    int64        `json:"size_bytes"`
	Availability string       `json:"availability"`
	Retained     bool         `json:"retained"`
	Omitted      string       `json:"omitted,omitempty"`
}

// Body returns the exact object expected in both volumes.
func (v BackupVersion) Body() artifact.Body {
	return artifact.Body{Key: v.Key, Integrity: artifact.Integrity{SizeBytes: v.SizeBytes, SHA256: v.SHA256}}
}

// omission returns the only reason a point may skip this version. During
// independent verification there is no live expiry clock or database.
func (v BackupVersion) omission(pastRetention bool) (string, bool) {
	switch artifact.Availability(v.Availability) {
	case artifact.Expired, artifact.CleanupPending, artifact.Excluded:
		return v.Availability, true
	case artifact.Available, artifact.Missing, artifact.Corrupt:
		if pastRetention && !v.Retained {
			return "past_retention", true
		}
		return "", v.Availability == string(artifact.Available)
	}
	return "", false
}

// ValidOmission rejects unknown skip reasons and inconsistent retention flags.
func (v BackupVersion) ValidOmission() bool {
	reason, ok := v.omission(v.Omitted == "past_retention")
	return ok && reason == v.Omitted
}

// BackupSnapshot belongs to the caller. Versions are ordered by file ID and numeric version.
type BackupSnapshot struct {
	Database    string          `json:"database"`
	Schema      string          `json:"schema"`
	At          time.Time       `json:"snapshot_at"`
	IndexSHA256 string          `json:"index_sha256"`
	Versions    []BackupVersion `json:"versions"`
}

// ExportBackup keeps the exporter transaction alive until dump has imported
// the same snapshot and finished. The optional online registration runs
// immediately after reading the file list, before history scans or pg_dump.
// No staged data is valid on any failure.
func ExportBackup(ctx context.Context, db *sql.DB, protect func(context.Context, []contract.Ref) error, dump func(context.Context, string, string) error) (BackupSnapshot, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return BackupSnapshot{}, err
	}
	defer tx.Rollback()
	var snapshot BackupSnapshot
	var id string
	err = tx.QueryRowContext(ctx, `
 SELECT pg_export_snapshot(), current_database(), current_schema(), statement_timestamp()
 WHERE (SELECT relnamespace FROM pg_class WHERE oid='artifacts'::regclass)=current_schema()::regnamespace`).
		Scan(&id, &snapshot.Database, &snapshot.Schema, &snapshot.At)
	if err != nil {
		return BackupSnapshot{}, fmt.Errorf("export database snapshot: %w", err)
	}
	snapshot.At = snapshot.At.UTC()
	snapshot.Versions, err = backupVersions(ctx, tx, snapshot.At)
	if err != nil {
		return BackupSnapshot{}, err
	}
	if protect != nil {
		refs := make([]contract.Ref, 0, len(snapshot.Versions))
		for _, v := range snapshot.Versions {
			if v.Omitted == "" {
				refs = append(refs, v.File)
			}
		}
		if err = protect(ctx, refs); err != nil {
			return BackupSnapshot{}, err
		}
	}
	snapshot.IndexSHA256, err = backupIndexDigest(ctx, tx)
	if err != nil {
		return BackupSnapshot{}, err
	}
	if err = dump(ctx, id, snapshot.Schema); err != nil {
		return BackupSnapshot{}, err
	}
	if err = tx.Commit(); err != nil {
		return BackupSnapshot{}, fmt.Errorf("confirm database snapshot: %w", err)
	}
	return snapshot, nil
}

func backupVersions(ctx context.Context, tx *sql.Tx, at time.Time) ([]BackupVersion, error) {
	rows, err := tx.QueryContext(ctx, "SELECT ''::text,"+artifactBodyColumns+" ORDER BY a.file_id COLLATE \"C\", a.version")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]BackupVersion, 0)
	for rows.Next() {
		a, err := scanArtifact(rows, at)
		if err != nil {
			return nil, err
		}
		v := BackupVersion{File: a.Ref, Key: a.Body.Key, SHA256: a.Body.SHA256, SizeBytes: a.Body.SizeBytes, Availability: a.Availability, Retained: a.Retained}
		reason, ok := v.omission(a.ExpiredForNewUse)
		if !ok {
			return nil, fmt.Errorf("required artifact %s/%s is %s", a.Ref.ID, a.Ref.Version, a.Availability)
		}
		v.Omitted = reason
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// CheckRestoredIndex compares an isolated restore to the exported point.
// Expiry is evaluated as of the backup, not the time of this verification.
func CheckRestoredIndex(ctx context.Context, db *sql.DB, snapshot BackupSnapshot) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var isolated bool
	if err := tx.QueryRowContext(ctx, "SELECT "+restoredIdentity, snapshot.Database, snapshot.Schema).Scan(&isolated); err != nil {
		return err
	}
	if !isolated {
		return errors.New("restored database or application schema does not match isolation requirements")
	}
	versions, err := backupVersions(ctx, tx, snapshot.At)
	if err != nil {
		return err
	}
	if !slices.Equal(versions, snapshot.Versions) {
		return errors.New("restored artifact index differs from backup manifest")
	}
	digest, err := backupIndexDigest(ctx, tx)
	if err != nil {
		return err
	}
	if digest != snapshot.IndexSHA256 {
		return errors.New("restored history differs from backup manifest")
	}
	return tx.Commit()
}

// Compare stable identities and event positions without exporting report payloads.
func backupIndexDigest(ctx context.Context, tx *sql.Tx) (string, error) {
	rows, err := tx.QueryContext(ctx, `
 SELECT item FROM (
  SELECT json_build_array('scenario',scenario_id,version,digest)::text AS item FROM scenario_versions
  UNION ALL SELECT json_build_array('plan',plan_id,digest,submission_generation)::text FROM plans
  UNION ALL SELECT json_build_array('run',run_id,status,stop_requested,slot_released_at IS NOT NULL)::text FROM runs
  UNION ALL SELECT json_build_array('step',run_id,step_key,status)::text FROM step_runs
  UNION ALL SELECT json_build_array('events',run_id,max(seq),count(*))::text FROM run_events GROUP BY run_id
  UNION ALL SELECT json_build_array('report',report_id,version,run_id,evaluation_id)::text FROM reports
  UNION ALL SELECT json_build_array('review',retrospective_id,version)::text FROM retrospectives
 ) x ORDER BY item COLLATE "C"`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	hash := sha256.New()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return "", err
		}
		hash.Write([]byte(value))
		hash.Write([]byte{'\n'})
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
