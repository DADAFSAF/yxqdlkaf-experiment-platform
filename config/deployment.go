// Package config reads deployment-supplied platform settings.
package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DatabaseSettings separates connection credentials from the recovery generation.
// The generation belongs to deployment state outside the business database backup.
type DatabaseSettings struct {
	// StateDir is supplied by the process after acquiring the instance lock.
	StateDir               string
	ArtifactRoot           string
	BackupRoot             string
	ReadOnlyArtifactRoot   string
	RestoredManifestSHA256 string
	RecordingExecutionPath string
	URL                    string
	Generation             string
	ReadOnly               bool
	ScenarioTest           bool
	PreviewBindingsPath    string
}

// Isolated reports whether the instance must exclude all operational writes,
// external execution and plan creation, including during startup.
func (s DatabaseSettings) Isolated() bool { return s.ReadOnly || s.ScenarioTest }

// ValidateRestore checks mode combinations before any database or tool access.
func (s DatabaseSettings) ValidateRestore() error {
	if (s.ReadOnlyArtifactRoot == "") != (s.RestoredManifestSHA256 == "") {
		return errors.New("restored artifacts require both root and manifest digest")
	}
	if s.ScenarioTest && (s.ReadOnly || s.ReadOnlyArtifactRoot == "" || s.URL == "" || s.Generation == "") {
		return errors.New("scenario verification requires a separate restore with database, generation and manifest")
	}
	if s.ReadOnlyArtifactRoot != "" {
		if !s.Isolated() || s.URL == "" || s.Generation == "" {
			return errors.New("restored artifact root requires an isolated database and generation")
		}
		if strings.HasPrefix(filepath.Base(filepath.Clean(s.ReadOnlyArtifactRoot)), ".partial-") {
			return errors.New("cannot start from an unpublished backup directory")
		}
	}
	return nil
}

// Database reads PostgreSQL settings injected by the deployment environment.
func Database() (DatabaseSettings, error) {
	settings := DatabaseSettings{URL: strings.TrimSpace(os.Getenv("PROVING_GROUND_DATABASE_URL")),
		Generation: strings.TrimSpace(os.Getenv("PROVING_GROUND_RECOVERY_GENERATION"))}
	if strings.ContainsRune(settings.Generation, 0) {
		return DatabaseSettings{}, errors.New("invalid deployment recovery generation")
	}
	if (settings.URL == "") != (settings.Generation == "") {
		return DatabaseSettings{}, errors.New("database URL and deployment recovery generation must be set together")
	}
	if value := os.Getenv("PROVING_GROUND_READ_ONLY"); value != "" {
		readOnly, err := strconv.ParseBool(value)
		if err != nil {
			return DatabaseSettings{}, errors.New("invalid read-only setting")
		}
		settings.ReadOnly = readOnly
	}
	settings.PreviewBindingsPath = strings.TrimSpace(os.Getenv("PROVING_GROUND_PREVIEW_BINDINGS"))
	settings.RecordingExecutionPath = strings.TrimSpace(os.Getenv("PROVING_GROUND_RECORDING_EXECUTION"))
	settings.ReadOnlyArtifactRoot = strings.TrimSpace(os.Getenv("PROVING_GROUND_RESTORED_ARTIFACT_ROOT"))
	settings.ArtifactRoot = strings.TrimSpace(os.Getenv("PROVING_GROUND_ARTIFACT_ROOT"))
	settings.BackupRoot = strings.TrimSpace(os.Getenv("PROVING_GROUND_BACKUP_ROOT"))
	settings.RestoredManifestSHA256 = strings.TrimSpace(os.Getenv("PROVING_GROUND_RESTORED_MANIFEST_SHA256"))
	if value := os.Getenv("PROVING_GROUND_RESTORE_SCENARIO_TEST"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return DatabaseSettings{}, errors.New("invalid restore scenario test setting")
		}
		settings.ScenarioTest = enabled
	}
	if err := settings.ValidateRestore(); err != nil {
		return DatabaseSettings{}, err
	}
	return settings, nil
}
