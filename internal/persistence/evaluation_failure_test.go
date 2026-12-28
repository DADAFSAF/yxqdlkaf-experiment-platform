package persistence

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

func TestPublicationDiagnosticPreservesCompletedEvaluation(t *testing.T) {
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `
		CREATE TEMP TABLE evaluations (evaluation_id text PRIMARY KEY, state text, recovery_attempts integer, failure_code text);
		INSERT INTO evaluations VALUES ('published','completed',1,NULL),('retry','running',1,NULL),('exhausted','running',3,NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}
	repo := Evaluations{DB: db}
	for _, tc := range []struct{ id, state, reason string }{
		{"published", "completed", ""},
		{"retry", "pending", "evaluation_publication_failed"},
		{"exhausted", "failed", "evaluation_publication_failed"},
	} {
		if err := repo.RecordFailure(ctx, tc.id, "evaluation_publication_failed", evaluation.MaxAttempts); err != nil {
			t.Fatal(err)
		}
		var state, reason string
		err := db.QueryRowContext(ctx, "SELECT state,COALESCE(failure_code,'') FROM evaluations WHERE evaluation_id=$1", tc.id).Scan(&state, &reason)
		if err != nil || state != tc.state || reason != tc.reason {
			t.Fatalf("%s: state=%s reason=%s err=%v", tc.id, state, reason, err)
		}
	}
}
