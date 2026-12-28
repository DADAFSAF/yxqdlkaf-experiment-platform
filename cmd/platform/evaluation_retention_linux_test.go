package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type retainedCase struct {
	run, want string
	ref       contract.Ref
	expiry    time.Time
}

// In the isolated schema, suppress claims until the service has stopped.
// Each job still comes from the terminal commit of a real comparison.
func queueRetainedReports(t *testing.T, h *serviceWithShutdown, db *sql.DB, plan planner.PlanRef) []retainedCase {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `
CREATE FUNCTION block_claim() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$;
CREATE TRIGGER pause_claim BEFORE UPDATE ON evaluations
FOR EACH ROW WHEN (OLD.initial AND OLD.state='pending' AND NEW.state='running')
EXECUTE FUNCTION block_claim();`)
	proxyOK(t, err)
	var cases []retainedCase
	for _, want := range []string{"verified", "expired", "missing", "corrupt", "cleanup_pending", "excluded_from_backup"} {
		var run struct {
			ID string `json:"run_id"`
		}
		replayCall(t, h, "runs", plan.Generation+":retention-"+want, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
		c := retainedCase{run: run.ID, want: want}
		for {
			err = db.QueryRowContext(ctx, `SELECT fixed_inputs#>>'{evidence_snapshot,0,file,id}',fixed_inputs#>>'{evidence_snapshot,0,file,version}'
FROM evaluations JOIN runs USING(run_id) WHERE run_id=$1 AND initial AND state='pending' AND slot_released_at IS NOT NULL`, run.ID).Scan(&c.ref.ID, &c.ref.Version)
			if !errors.Is(err, sql.ErrNoRows) {
				proxyOK(t, err)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cases = append(cases, c)
	}
	h.Shutdown()
	_, err = db.ExecContext(ctx, "DROP TRIGGER pause_claim ON evaluations; DROP FUNCTION block_claim()")
	proxyOK(t, err)
	return cases
}

// Enter cleanup synchronously at the open/close boundary of the original reader.
type expiryReader struct {
	lifecycle *artifact.Lifecycle
	target    contract.Ref
	cross     func()
	held      bool
}

func (r *expiryReader) Open(ctx context.Context, ref contract.Ref) (io.ReadCloser, error) {
	reader, err := r.lifecycle.Open(ctx, ref)
	if err != nil || ref != r.target {
		return reader, err
	}
	r.cross()
	r.held = errors.Is(r.lifecycle.Cleanup(ctx, ref), artifact.ErrArtifactInUse)
	return reader, nil
}

func testReportRetention(t *testing.T, h *serviceWithShutdown, db *sql.DB, root string, plan planner.PlanRef) {
	t.Helper()
	cases := queueRetainedReports(t, h, db, plan)
	ctx := t.Context()
	store, err := artifact.OpenLocalStore(root)
	proxyOK(t, err)
	defer store.Close()
	clock := time.Now()
	index := persistence.ArtifactIndex{DB: db, Now: func() time.Time { return clock }}
	pub, err := artifact.NewPublisher(store, index)
	proxyOK(t, err)
	life, err := artifact.NewLifecycle(pub, index)
	proxyOK(t, err)
	for i, c := range cases {
		rec, err := index.Find(ctx, c.ref)
		proxyOK(t, err)
		if rec.ExpiresAt == nil {
			t.Fatal("missing producer expiry")
		}
		cases[i].expiry = *rec.ExpiresAt
		clock = *rec.ExpiresAt
		path := filepath.Join(root, "objects", rec.Body.Key+".body")
		switch c.want {
		case "expired":
			proxyOK(t, life.Cleanup(ctx, c.ref))
		case "missing", "corrupt":
			if c.want == "missing" {
				proxyOK(t, os.Remove(path))
			} else {
				proxyOK(t, os.WriteFile(path, []byte("damaged"), 0600))
			}
			if err := life.Cleanup(ctx, c.ref); !errors.Is(err, artifact.ErrBodyMissing) && !errors.Is(err, artifact.ErrIntegrity) {
				t.Fatal("expected cleanup diagnosis", err)
			}
		case "cleanup_pending":
			proxyOK(t, index.BeginCleanup(ctx, c.ref))
		case "excluded_from_backup":
			_, err = db.ExecContext(ctx, "UPDATE artifacts SET availability='excluded_from_backup' WHERE file_id=$1 AND version=$2", c.ref.ID, c.ref.Version)
			proxyOK(t, err)
		}
	}
	first := cases[0]
	clock = first.expiry.Add(-time.Microsecond)
	reader := &expiryReader{lifecycle: life, target: first.ref, cross: func() { clock = first.expiry }}
	repo := persistence.Evaluations{DB: db}
	worker := evaluation.Worker{Repository: repo, Artifacts: reader}
	proxyOK(t, worker.Sweep(ctx))
	if !reader.held {
		t.Fatal("cleanup bypassed an open evaluation reader")
	}
	proxyOK(t, life.Cleanup(ctx, first.ref))
	// Finalize the pending cleanup after publication. The report must retain
	// the observed gap even though the live file now has another state.
	for _, c := range cases {
		if c.want == "cleanup_pending" {
			clock = c.expiry
			proxyOK(t, life.Cleanup(ctx, c.ref))
		}
	}
	proxyOK(t, worker.Sweep(ctx))
	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			v, err := repo.FindReport(ctx, c.run, "")
			proxyOK(t, err)
			var body evaluation.Result
			proxyOK(t, json.Unmarshal(v.Body, &body))
			if v.Version != "v1" || body.RunStatus != "completed" || body.DataComparison == nil || body.DataComparison.Missing != 1 || len(body.Evidence) != 1 || body.Evidence[0].File != c.ref || body.Evidence[0].Status != c.want {
				t.Fatalf("expected %s for %v, got %+v", c.want, c.ref, body.Evidence)
			}
			dims := map[string]string{}
			for _, dim := range body.Dimensions {
				dims[dim.Name] = dim.Status
			}
			wantEvidence := "unverified"
			if c.want == "verified" {
				wantEvidence = "passed"
			}
			if dims["execution"] != "passed" || dims["cleanup"] != "passed" || dims["evidence"] != wantEvidence {
				t.Fatalf("unexpected dimensions: %v", dims)
			}
			var ok bool
			proxyOK(t, db.QueryRowContext(ctx, `SELECT slot_released_at IS NOT NULL AND
                (SELECT count(*) FROM attempts WHERE run_id=$1)=1 AND
                (SELECT count(*) FROM reports WHERE run_id=$1)=1 FROM runs WHERE run_id=$1`, c.run).Scan(&ok))
			if !ok {
				t.Fatal("unexpected release, dispatch or publication count")
			}
		})
	}
}
