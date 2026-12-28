package main

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

// Seed the released input use paired with each historical upload association.
// This records past consumption without creating a live usage lock.
func recordFixtureUses(t *testing.T, db *sql.DB, run, fileID string) {
	t.Helper()
	result, err := db.ExecContext(t.Context(), `
		INSERT INTO artifact_uses(run_id,step_key,attempt_id,input_slot,artifact_id,bound_at,released_at,release_reason)
		SELECT t.run_id,t.step_key,t.attempt_id,v.evidence_id,a.artifact_id,now(),now(),'{"code":"attempt_terminal"}'
		FROM evidence v JOIN artifacts a USING(artifact_id)
		JOIN LATERAL (SELECT run_id,step_key,attempt_id FROM attempts
			WHERE run_id=v.run_id AND operation_type='start' ORDER BY attempt_id LIMIT 1) t ON true
		WHERE v.run_id=$1 AND a.file_id=$2`, run, fileID)
	proxyOK(t, err)
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		t.Fatal("missing input uses", n, err)
	}
}

// Attach a historical uploaded file to an isolated first report. Both versions
// are real local artifacts. Reassessment must use only the published version.
func TestReassessmentUploadBinding(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":sample", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	awaitReplay(t, h, run.ID)
	h.(*serviceWithShutdown).Shutdown()
	before := calls.total.Load()
	sample := addBackupFixture(t, settings, db, run.ID)
	want := evaluation.Evidence{ID: "fixture-1", File: sample.Ref}
	original := []evaluation.EvidenceResult{{Evidence: want, Status: "verified"}}
	raw, err := json.Marshal(original)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `UPDATE reports SET body=jsonb_set(body,'{evidence}',$2::jsonb) WHERE run_id=$1 AND version='v1'`, run.ID, string(raw))
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `UPDATE evaluations SET evidence_refs='["fixture-1"]' WHERE run_id=$1 AND initial`, run.ID)
	proxyOK(t, err)
	store := persistence.Evaluations{DB: db}
	request := evaluation.Reassessment{Rule: evaluation.HTTPTaskRule}
	accept := func(key string) string {
		t.Helper()
		job, err := store.Reassess(ctx, run.ID, key, request)
		proxyOK(t, err)
		return job.ID
	}
	change := func(stmt string) {
		t.Helper()
		result, err := db.ExecContext(ctx, stmt, sample.Ref.ID)
		proxyOK(t, err)
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			t.Fatal(count, err)
		}
	}
	change(`UPDATE evidence SET artifact_id=(SELECT artifact_id FROM artifacts WHERE file_id=$1 AND version=2) WHERE evidence_id='fixture-1'`)
	mismatch := accept("mismatch")
	job, ok, err := store.Begin(ctx, mismatch, evaluation.MaxAttempts)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	var frozen evaluation.Result
	proxyOK(t, json.Unmarshal(job.FixedInputs, &frozen))
	if len(frozen.Pinned) != 1 || frozen.Pinned[0].Evidence != want || frozen.Pinned[0].Status != "missing" {
		t.Errorf("lost original binding at acceptance: %+v", frozen.Pinned)
	}
	change(`UPDATE evidence SET artifact_id=(SELECT artifact_id FROM artifacts WHERE file_id=$1 AND version=1) WHERE evidence_id='fixture-1'`)
	if mismatch != accept("mismatch") {
		t.Fatal("replaced interrupted evaluation")
	}
	change(`UPDATE artifacts SET retained=false,expires_at=now()-interval '1 day' WHERE file_id=$1 AND version=1`)
	expired := accept("expired")
	change(`UPDATE artifacts SET retained=true WHERE file_id=$1 AND version=1`)
	// Two simultaneous retries must observe the same durable snapshot.
	type acceptance struct {
		job persistence.EvaluationView
		err error
	}
	results := make(chan acceptance, 2)
	for range 2 {
		go func() {
			job, err := store.Reassess(ctx, run.ID, "kept", request)
			results <- acceptance{job, err}
		}()
	}
	first, second := <-results, <-results
	proxyOK(t, first.err)
	proxyOK(t, second.err)
	kept := first.job.ID
	if kept == "" || kept != second.job.ID {
		t.Fatal("duplicate evaluation for one key")
	}
	restart, reopened, err := configureService(ctx, settings, false)
	proxyOK(t, err)
	defer reopened.Close()
	defer restart.(*serviceWithShutdown).Shutdown()
	path := "runs/" + run.ID
	draft := retrospective.Draft{Source: "human", Notes: retrospective.Notes{Title: "Evidence", Facts: "Upload retention"}}
	check := func(id, status string, download int) {
		t.Helper()
		waitEvaluation(t, reopened, id, "completed")
		var version string
		proxyOK(t, reopened.QueryRowContext(ctx, `SELECT version FROM reports WHERE run_id=$1 AND evaluation_id=$2`, run.ID, id).Scan(&version))
		draft.Reports = append(draft.Reports, retrospective.Reference{RunID: run.ID, ReportID: run.ID + "-report", Version: version})
		var result struct{ Result evaluation.Result }
		replayCall(t, restart, path+"/report?version="+version, "", nil, 200, &result)
		evidence := result.Result.Evidence
		if len(evidence) != 1 || evidence[0].Evidence != want || evidence[0].Status != status {
			t.Errorf("%s want %s for original file, got %+v", version, status, evidence)
		}
		replayCall(t, restart, path+"/evidence/"+want.ID+"/content?report_id="+run.ID+"-report&report_version="+version, "", nil, download, nil)
	}
	check(mismatch, "missing", 404)
	check(expired, "expired", 200)
	check(kept, "verified", 200)
	checkAttempts(t, reopened, mismatch, 2, "completed")
	var rev retrospective.Revision
	replayCall(t, restart, "retrospectives", "", draft, 201, &rev)
	export := httptest.NewRecorder()
	restart.ServeHTTP(export, httptest.NewRequest("GET", "/api/v3/retrospectives/"+rev.ID+"/export?version="+rev.Version, nil))
	for _, pair := range []string{"发布时 `missing` · 导出时 暂不可核验", "发布时 `expired` · 导出时 可用", "发布时 `verified` · 导出时 可用"} {
		if export.Code != 200 || !strings.Contains(export.Body.String(), pair) {
			t.Errorf("missing %q in export (%d)", pair, export.Code)
		}
	}
	if calls.total.Load() != before {
		t.Fatal("reassessment dispatched tool")
	}
}
