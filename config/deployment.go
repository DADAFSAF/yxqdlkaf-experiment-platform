// Package config reads deployment-supplied platform settings.
package config

import (
	"errors"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DatabaseSettings separates connection credentials from the recovery generation.
// The generation belongs to deployment state outside the business database backup.
type DatabaseSettings struct {
	Port               int
	HTTPTimeoutSeconds int
	MaxActiveSteps     uint16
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

// Database loads application defaults and the deployment credentials.
func Database() (DatabaseSettings, error) {
	app, err := loadApplication()
	if err != nil {
		return DatabaseSettings{}, err
	}
	return app.databaseSettings()
}

// databaseSettings keeps the database credential and restore switches outside release defaults.
func (app applicationSettings) databaseSettings() (DatabaseSettings, error) {
	url := app.DatabaseURL
	if override, ok := os.LookupEnv("PROVING_GROUND_DATABASE_URL"); ok {
		url = override
	}
	settings := DatabaseSettings{
		URL:                strings.TrimSpace(url),
		Port:               app.Port,
		HTTPTimeoutSeconds: app.HTTPTimeoutSeconds,
		MaxActiveSteps:     app.MaxActiveSteps,
		Generation:         strings.TrimSpace(app.Generation)}
	if err := settings.validateConnection(); err != nil {
		return DatabaseSettings{}, err
	}
	return app.withRestoreSettings(settings)
}

func (settings DatabaseSettings) validateConnection() error {
	if settings.Generation != "" && !common.ValidDeploymentGeneration(settings.Generation) {
		return errors.New("invalid deployment recovery generation")
	}
	if settings.URL == "" && settings.Generation != "" {
		return errors.New("missing PROVING_GROUND_DATABASE_URL")
	}
	if settings.URL != "" && settings.Generation == "" {
		return errors.New("missing recovery_generation or PROVING_GROUND_RECOVERY_GENERATION")
	}
	return nil
}

func (app applicationSettings) withRestoreSettings(settings DatabaseSettings) (DatabaseSettings, error) {
	if value := os.Getenv("PROVING_GROUND_READ_ONLY"); value != "" {
		readOnly, err := strconv.ParseBool(value)
		if err != nil {
			return DatabaseSettings{}, errors.New("invalid read-only setting")
		}
		settings.ReadOnly = readOnly
	}
	settings.PreviewBindingsPath = strings.TrimSpace(app.PreviewBindingsPath)
	settings.RecordingExecutionPath = strings.TrimSpace(app.RecordingExecutionPath)
	settings.ReadOnlyArtifactRoot = strings.TrimSpace(os.Getenv("PROVING_GROUND_RESTORED_ARTIFACT_ROOT"))
	settings.ArtifactRoot = strings.TrimSpace(app.ArtifactRoot)
	settings.BackupRoot = strings.TrimSpace(app.BackupRoot)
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
