package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5/stdlib"
)

type fileDigest struct {
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

type backupManifest struct {
	Platform   string `json:"platform"`
	Point      string `json:"point_id"`
	Generation string `json:"submission_generation"`
	persistence.BackupSnapshot
	Dump      fileDigest `json:"database_dump"`
	Completed time.Time  `json:"completed_at"`
}

const backupFormat = "proving-ground-v3/1"

func backupCommand(ctx context.Context, state, parent, verify, digest string) error {
	if (parent == "") == (verify == "") || (verify == "") != (digest == "") || state == "" {
		return errors.New("use --backup DIRECTORY or --verify-backup POINT_DIRECTORY --manifest-sha256 DIGEST")
	}
	var m backupManifest
	var err error
	dir := verify
	if verify != "" {
		root, resolveErr := publishedBackupRoot(verify)
		if resolveErr != nil {
			return resolveErr
		}
		m, err = verifyPoint(ctx, root, digest, filepath.Base(filepath.Clean(verify)))
	} else {
		var settings config.DatabaseSettings
		settings, err = config.Database()
		if err != nil {
			return err
		}
		settings.StateDir = state
		m, digest, err = maintenanceBackup(ctx, settings, parent)
		dir = filepath.Join(parent, m.Point)
	}
	if err != nil {
		return err
	}
	return writeBackupReceipt(os.Stdout, m, digest, dir)
}

func writeBackupReceipt(out io.Writer, m backupManifest, digest, dir string) error {
	total := m.Dump.SizeBytes
	for _, v := range m.Versions {
		if v.Omitted == "" {
			total += v.SizeBytes
		}
	}
	return json.NewEncoder(out).Encode(backupReceipt{
		Status: "complete", Platform: m.Platform, Database: m.Database, Point: m.Point, Directory: dir, ManifestSHA256: digest,
		SnapshotAt: m.At, CompletedAt: m.Completed, PayloadBytes: total, Versions: len(m.Versions),
	})
}

func maintenanceBackup(ctx context.Context, s config.DatabaseSettings, parent string) (m backupManifest, digest string, err error) {
	if s.Isolated() || s.URL == "" || s.StateDir == "" || parent == "" {
		return m, "", errors.New("backup requires a stopped writable deployment and a destination")
	}
	lock, err := instance.TryLock(s.StateDir)
	if err != nil {
		return m, "", err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	decision, err := (instance.IntakeStore{Root: s.StateDir, Generation: s.Generation}).LockPaused()
	if err != nil {
		return m, "", err
	}
	defer func() { err = errors.Join(err, decision.Close()) }()
	return stoppedPoint(ctx, s, parent, nil)
}

// Reuse the already checked pool during migration: a valid prior schema
// cannot pass the candidate's full schema check until migration finishes.
func stoppedPoint(ctx context.Context, s config.DatabaseSettings, parent string, prior *sql.DB) (m backupManifest, digest string, err error) {
	root := s.ArtifactRoot
	if s.RecordingExecutionPath != "" {
		local, e := config.ReadRecordingExecution(s.RecordingExecutionPath)
		if e != nil {
			return m, "", e
		}
		root = local.ArtifactRoot
	}
	source, err := artifact.OpenReadOnlyVolume(root)
	if err != nil {
		return m, "", err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	return createPoint(ctx, s, parent, backupSource{offline: source, prior: prior})
}

func migrationBackup(ctx context.Context, s config.DatabaseSettings, db *sql.DB, out io.Writer) error {
	if s.BackupRoot == "" {
		return errors.New("set PROVING_GROUND_BACKUP_ROOT for a populated database upgrade")
	}
	m, digest, err := stoppedPoint(ctx, s, s.BackupRoot, db)
	if err != nil {
		return err
	}
	return writeBackupReceipt(out, m, digest, filepath.Join(s.BackupRoot, m.Point))
}

type backupSource struct {
	prior   *sql.DB
	offline *artifact.ReadOnlyVolume
	online  *artifact.Lifecycle
}
type backupCopier interface {
	CopyVersion(context.Context, *artifact.LocalStore, artifact.Body) error
}

func createPoint(ctx context.Context, s config.DatabaseSettings, parent string, source backupSource) (m backupManifest, digest string, err error) {
	if parent == "" || (source.offline == nil) == (source.online == nil) {
		return m, "", errors.New("invalid backup source or destination")
	}
	tmp, err := os.MkdirTemp(parent, ".partial-")
	if err != nil {
		return m, "", err
	}
	defer func() {
		if tmp != "" {
			err = errors.Join(err, os.RemoveAll(tmp))
		}
	}()
	m = backupManifest{Platform: backupFormat, Point: rand.Text(), Generation: s.Generation}
	digest, err = stagePoint(ctx, s.URL, tmp, &m, source)
	if err != nil {
		return m, "", err
	}
	if err = os.Rename(tmp, filepath.Join(parent, m.Point)); err != nil {
		return m, "", err
	}
	tmp = ""
	if err = syncBackupDir(parent); err != nil {
		return m, "", fmt.Errorf("confirm point %s after rename: %w", m.Point, err)
	}
	return m, digest, nil
}

// stagePoint exports, verifies and syncs the staged files before the atomic rename.
func stagePoint(ctx context.Context, dsn, tmp string, m *backupManifest, source backupSource) (string, error) {
	if err := exportPoint(ctx, dsn, tmp, m, source); err != nil {
		return "", err
	}
	m.Completed = time.Now().UTC()
	digest, err := writeManifest(tmp, *m)
	if err != nil {
		return "", err
	}
	if _, err = verifyPoint(ctx, tmp, digest, m.Point); err != nil {
		return "", err
	}
	if err = syncBackupDir(tmp); err != nil {
		return "", err
	}
	return digest, ctx.Err()
}

func exportPoint(ctx context.Context, dsn, dir string, m *backupManifest, source backupSource) (err error) {
	cfg, err := parseDatabaseConfig(dsn)
	if err != nil {
		return err
	}
	env, err := dumpEnvironment(dsn, cfg)
	if err != nil {
		return err
	}
	db := source.prior
	if db == nil {
		db = stdlib.OpenDB(*cfg)
		defer func() { err = errors.Join(err, db.Close()) }()
		if err = persistence.CheckDeployment(ctx, db); err != nil {
			return err
		}
	}
	var copier backupCopier = source.offline
	var protect func(context.Context, []contract.Ref) error
	if source.online != nil {
		use, e := source.online.BeginBackup(ctx)
		if e != nil {
			return e
		}
		defer use.Close()
		protect = use.Protect
		copier = use
	}
	m.BackupSnapshot, err = persistence.ExportBackup(ctx, db, protect, func(ctx context.Context, id, schema string) error {
		dump, e := dumpDatabase(ctx, env, id, schema, filepath.Join(dir, "database.dump"))
		m.Dump = dump
		return e
	})
	if err != nil {
		return err
	}
	return copyVersions(ctx, copier, dir, m.Versions)
}

func copyVersions(ctx context.Context, source backupCopier, dir string, versions []persistence.BackupVersion) (err error) {
	dst, err := artifact.OpenLocalStore(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dst.Close()) }()
	for _, v := range versions {
		if v.Omitted != "" {
			continue
		}
		if err = source.CopyVersion(ctx, dst, v.Body()); err != nil {
			return fmt.Errorf("copy required artifact %s/%s: %w", v.File.ID, v.File.Version, err)
		}
	}
	return nil
}

func syncBackupDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
