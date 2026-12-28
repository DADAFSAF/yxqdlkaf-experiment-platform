package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func checkRestoreIdentity(t *testing.T, db *sql.DB, m backupManifest) {
	t.Helper()
	// Keep all rows and both digests identical. Only the identity differs.
	same := m.BackupSnapshot
	if err := db.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&same.Database); err != nil {
		t.Fatal(err)
	}
	if persistence.CheckRestoredIndex(t.Context(), db, same) == nil {
		t.Error("accepted original database as isolated restore")
	}
	wrong := m.BackupSnapshot
	wrong.Schema += "_other"
	if persistence.CheckRestoredIndex(t.Context(), db, wrong) == nil {
		t.Error("accepted different application schema")
	}
}

func checkRestorePrivilegeDrift(t *testing.T, h http.Handler, s config.DatabaseSettings, adminURL, schema string) {
	t.Helper()
	reader, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal("invalid reader settings")
	}
	admin, err := pgx.ParseConfig(adminURL)
	if err != nil || reader.Database != admin.Database || reader.User == admin.User {
		t.Fatal("use a distinct read-only account in the restored database")
	}
	db := stdlib.OpenDB(*admin)
	defer db.Close()
	table := pgx.Identifier{schema, "runs"}.Sanitize()
	role := pgx.Identifier{reader.User}.Sanitize()
	probe := func(want int) {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if res.Code != want {
			t.Errorf("restore readiness = %d, want %d", res.Code, want)
		}
	}
	probe(200)
	func() {
		if _, err := db.Exec("GRANT UPDATE (status) ON " + table + " TO " + role); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.Exec("REVOKE UPDATE (status) ON " + table + " FROM " + role); err != nil {
				t.Error(err)
			}
		}()
		probe(503)
		t.Run("restart", func(t *testing.T) { rejectRestoreService(t, s) })
	}()
	probe(200)
}
