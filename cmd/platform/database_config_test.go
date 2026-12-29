package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresConnectionOptions(t *testing.T) {
	const base = "postgres://tester:private@db.invalid/lab?sslmode=disable&search_path=lab"
	for _, dsn := range []string{base + "&gssencmode=disable", "user=tester dbname=lab search_path=lab gssencmode=disable"} {
		cfg, err := parseDatabaseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := cfg.RuntimeParams["gssencmode"]; exists || cfg.RuntimeParams["search_path"] != "lab" {
			t.Fatal("unexpected runtime options")
		}
	}
	for _, option := range []string{"require", "prefer", "disable&gssencmode=require", "require&gssencmode=disable"} {
		if _, err := parseDatabaseConfig(base + "&gssencmode=" + option); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("expected sanitized rejection", option)
		}
	}
	cfg, err := parseDatabaseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	env, err := dumpEnvironment(base+"&gssencmode=disable", cfg)
	if err != nil || !slices.Contains(env, "PGGSSENCMODE=disable") || !slices.Contains(env, "PGSSLMODE=disable") {
		t.Fatal("missing backup options", err)
	}
	if _, err := dumpEnvironment(base+"&gssencmode=require", cfg); !errors.Is(err, errUnsupportedGSSMode) {
		t.Fatal("unsafe backup mode", err)
	}
}

func TestDatabaseFailureReason(t *testing.T) {
	for want, cause := range map[string]error{
		"timeout": context.DeadlineExceeded, "cancelled": context.Canceled,
		"authentication_failed":    &pgconn.PgError{Code: "28P01", Detail: "private"},
		"permission_denied":        &pgconn.PgError{Code: "42501", Message: "private"},
		"connection_failed":        &pgconn.ConnectError{},
		"verification_copy":        persistence.ErrVerificationCopy,
		"schema_validation_failed": errors.New("private"),
	} {
		if got := databaseFailureReason(fmt.Errorf("private: %w", cause)); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestRunStorageReadiness(t *testing.T) {
	settings := config.DatabaseSettings{URL: replayDatabase(t) + "&gssencmode=disable"}
	_, db, err := configureService(t.Context(), settings, true)
	if db != nil {
		t.Cleanup(func() { db.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	// Keep session changes confined to the same connection used by the handler.
	db.SetMaxOpenConns(1)
	h := deploymentReadiness(db, func() (runtime.IntakeStatus, error) { return runtime.IntakeStatus{Paused: true}, nil })
	check := func(status int) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("ready status %d, expected %d, %s", w.Code, status, w.Body)
		}
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	check(200)
	exec("SET default_transaction_read_only=on")
	check(503)
	exec("RESET default_transaction_read_only")
	check(200)
	exec("ALTER TABLE requests RENAME TO missing_requests")
	check(503)
	exec("ALTER TABLE missing_requests RENAME TO requests")
	check(200)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := persistence.CheckRunAccess(ctx, db); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
