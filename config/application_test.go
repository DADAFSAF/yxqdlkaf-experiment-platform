package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestApplicationSettings(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "site.yml")
	t.Setenv("PROVING_GROUND_CONFIG", path)
	key := "PROVING_GROUND_RECOVERY_GENERATION"
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("recovery_generation: site")
	cfg, err := loadApplication()
	if err != nil || cfg.Generation != "site" {
		t.Fatal("missing site setting", err)
	}
	t.Setenv(key, "override")
	cfg, err = loadApplication()
	if err != nil || cfg.Generation != "override" {
		t.Fatal("missing override", err)
	}
	for _, body := range []string{"unknown: sensitive", "{}\n---\n{}", strings.Repeat("x", 65537)} {
		write(body)
		if _, err = loadApplication(); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("unsafe settings")
		}
	}
	t.Setenv("PROVING_GROUND_CONFIG", "site.yml")
	write("recovery_generation: relative")
	if _, err = loadApplication(); err == nil {
		t.Fatal("relative path accepted")
	}
}

func TestDeploymentMissingSetting(t *testing.T) {
	for _, tc := range []struct{ url, generation, missing string }{
		{"postgres://user:sensitive@localhost/db", "", "PROVING_GROUND_RECOVERY_GENERATION"},
		{"", "sensitive", "PROVING_GROUND_DATABASE_URL"},
	} {
		t.Setenv("PROVING_GROUND_DATABASE_URL", tc.url)
		_, err := (applicationSettings{Generation: tc.generation}).databaseSettings()
		if err == nil || !strings.Contains(err.Error(), tc.missing) || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("missing setting not identified safely", tc.missing)
		}
	}
}

func TestSiteDeploymentSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "application.yml")
	t.Setenv("PROVING_GROUND_CONFIG", path)
	for _, key := range []string{"PROVING_GROUND_DATABASE_URL", "PROVING_GROUND_RECOVERY_GENERATION"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Database(); err == nil {
		t.Fatal("missing explicit file accepted")
	}
	write("database_url: postgres://example/db\nrecovery_generation: site\nport: 8096\nhttp_timeout_seconds: 12\nmax_active_steps: 4")
	cfg, err := Database()
	if err != nil || cfg.URL != "postgres://example/db" || cfg.Port != 8096 || cfg.HTTPTimeoutSeconds != 12 || cfg.MaxActiveSteps != 4 {
		t.Fatal("site settings not applied", err)
	}
	t.Setenv("PROVING_GROUND_DATABASE_URL", "postgres://override/db")
	cfg, err = Database()
	if err != nil || cfg.URL != "postgres://override/db" {
		t.Fatal("override not applied", err)
	}
	for _, body := range []string{"port: 0", "port: 65536", "http_timeout_seconds: -1", "max_active_steps: 9", "max_active_steps: 1"} {
		write(body)
		if _, err := loadApplication(); err == nil {
			t.Fatal("accepted", body)
		}
	}
}

func TestDefaultSitePath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux site file")
	}
	path := filepath.Join(t.TempDir(), "application.yml")
	t.Setenv("PROVING_GROUND_CONFIG", "")
	cfg, err := loadSite(path)
	if err != nil || cfg.Port != 8095 || cfg.HTTPTimeoutSeconds != 5 || cfg.MaxActiveSteps != 2 {
		t.Fatal("defaults", err)
	}
	if err := os.WriteFile(path, []byte("database_url: sensitive\nport: 9010"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadSite(path)
	if err != nil || cfg.Port != 9010 {
		t.Fatal("implicit site file", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSite(path); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal("unsafe site file")
	}
}

func TestSiteRejectsEmptyValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "application.yml")
	t.Setenv("PROVING_GROUND_CONFIG", path)
	for _, body := range []string{"null", "port:", "max_active_steps: null", "http_timeout_seconds: ~", "database_url: sensitive\nrecovery_generation:"} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadApplication(); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("expected sanitized rejection for %q", strings.Split(body, ":")[0])
		}
	}
}

func TestDeploymentRejectsMalformedGeneration(t *testing.T) {
	t.Setenv("PROVING_GROUND_DATABASE_URL", "postgres://example/experiment")
	for _, generation := range []string{"wrong:scope", "line\nbreak", strings.Repeat("x", 255)} {
		_, err := (applicationSettings{Generation: generation}).databaseSettings()
		if err == nil || err.Error() != "invalid deployment recovery generation" {
			t.Fatalf("expected sanitized generation error, got %v", err)
		}
	}
}
