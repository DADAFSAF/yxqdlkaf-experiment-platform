package config

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"go.yaml.in/yaml/v3"
)

//go:embed application.yml
var applicationDefaults []byte

const siteConfigPath = "/etc/yxqdlkaf-experiment-platform/application.yml"

type applicationSettings struct {
	DatabaseURL            string `yaml:"database_url"`
	Port                   int    `yaml:"port"`
	HTTPTimeoutSeconds     int    `yaml:"http_timeout_seconds"`
	MaxActiveSteps         uint16 `yaml:"max_active_steps"`
	Generation             string `yaml:"recovery_generation"`
	ArtifactRoot           string `yaml:"artifact_root"`
	BackupRoot             string `yaml:"backup_root"`
	PreviewBindingsPath    string `yaml:"preview_bindings"`
	RecordingExecutionPath string `yaml:"recording_execution"`
}

// loadApplication never searches the working directory for credentials.
func loadApplication() (applicationSettings, error) {
	return loadSite(siteConfigPath)
}

func loadSite(defaultPath string) (applicationSettings, error) {
	var cfg applicationSettings
	if err := cfg.decode(applicationDefaults); err != nil {
		return cfg, err
	}
	path := os.Getenv("PROVING_GROUND_CONFIG")
	explicit := path != ""
	if !explicit && runtime.GOOS == "linux" {
		path = defaultPath
	}
	if path != "" {
		if err := cfg.readSite(path, explicit); err != nil {
			return applicationSettings{}, err
		}
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return applicationSettings{}, errors.New("invalid application.yml port")
	}
	if cfg.HTTPTimeoutSeconds < 1 || cfg.HTTPTimeoutSeconds > 86400 {
		return applicationSettings{}, errors.New("invalid application.yml http_timeout_seconds")
	}
	if !validStepLimit(cfg.MaxActiveSteps) {
		return applicationSettings{}, errors.New("invalid application.yml max_active_steps")
	}
	if value, ok := os.LookupEnv("PROVING_GROUND_RECOVERY_GENERATION"); ok {
		cfg.Generation = value
	}
	if value, ok := os.LookupEnv("PROVING_GROUND_ARTIFACT_ROOT"); ok {
		cfg.ArtifactRoot = value
	}
	if value, ok := os.LookupEnv("PROVING_GROUND_BACKUP_ROOT"); ok {
		cfg.BackupRoot = value
	}
	if value, ok := os.LookupEnv("PROVING_GROUND_PREVIEW_BINDINGS"); ok {
		cfg.PreviewBindingsPath = value
	}
	if value, ok := os.LookupEnv("PROVING_GROUND_RECORDING_EXECUTION"); ok {
		cfg.RecordingExecutionPath = value
	}
	return cfg, nil
}

// decode 拒绝拼错的字段及多文档输入，错误中不包含配置值。
func (cfg *applicationSettings) decode(data []byte) error {
	// YAML null leaves an existing Go scalar unchanged. Reject it before
	// overlaying the site file so a blank field cannot silently inherit a default.
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return errors.New("application.yml requires a mapping")
	}
	for _, field := range doc.Content[0].Content {
		if field.Kind != yaml.ScalarNode || field.ShortTag() == "!!null" || field.ShortTag() == "!!merge" {
			return errors.New("application.yml requires non-null scalar settings")
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if dec.Decode(cfg) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid application.yml")
	}
	return nil
}

// readSite permits a missing implicit site file, never a missing explicit one.
func (cfg *applicationSettings) readSite(path string, explicit bool) error {
	info, err := os.Lstat(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return errors.New("invalid PROVING_GROUND_CONFIG or default site file")
	}
	f, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open site application.yml")
	}
	defer f.Close()
	return cfg.decodeSite(f, info)
}

func (cfg *applicationSettings) decodeSite(f *os.File, info os.FileInfo) error {
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("site application.yml changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 || cfg.decode(data) != nil {
		return errors.New("invalid site application.yml content")
	}
	if cfg.DatabaseURL != "" && runtime.GOOS != "windows" && opened.Mode().Perm()&0037 != 0 {
		return errors.New("site application.yml with database_url requires mode 0600 or 0640")
	}
	return nil
}
