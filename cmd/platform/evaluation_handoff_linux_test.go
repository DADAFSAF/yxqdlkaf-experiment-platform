package main

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestEvaluationHandoff(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	t.Cleanup(func() {
		if calls.total.Load() != 0 {
			t.Error("evaluation dispatched a tool")
		}
	})
	h.(*serviceWithShutdown).Shutdown() // Exercise the durable queue without a competing worker.
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms,finished_at,slot_released_at,cleanup)
 VALUES('run',$1,'completed',now(),now()+interval '1 minute',1000,now(),now(),'{"reclaimed":true}')`, plan.ID)
	exec(`INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
 SELECT run_id,1,'run_finished',finished_at,finished_at,'{"status":"completed","evaluation_id":"other"}' FROM runs WHERE run_id='run';
 UPDATE runs SET outcome_event_seq=1 WHERE run_id='run';
 INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at)
 VALUES('initial','run','r1','pending',true,'{}',now()),('retry','run','r2','pending',false,'{}',now())`)
	repo := persistence.Evaluations{DB: db}
	blocked := func(id string) {
		t.Helper()
		ids, err := repo.PendingEvaluations(ctx, 10)
		if err != nil || len(ids) != 0 {
			t.Errorf("unexpected queue %v: %v", ids, err)
		}
		if _, ok, err := repo.Begin(ctx, id, 3); err != nil || ok {
			t.Errorf("claimed %s without origin: %v", id, err)
		}
	}
	blocked("initial")
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{evaluation_id}','"initial"') WHERE run_id='run'`)
	job, ok, err := repo.Begin(ctx, "initial", 3)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	result := evaluation.Result{Dimensions: []evaluation.Dimension{{Name: "execution", Status: "passed"}}}
	changed := job
	changed.FixedInputs = []byte(`{"flow_count":100}`)
	if repo.Publish(ctx, changed, result) == nil {
		t.Error("published changed inputs")
	}
	changed = job
	changed.EvidenceIDs = []string{"unrelated"}
	extra := result
	extra.Evidence = []evaluation.EvidenceResult{{Evidence: evaluation.Evidence{ID: "unrelated"}, Status: "missing"}}
	if repo.Publish(ctx, job, extra) == nil {
		t.Error("published evidence outside the claimed job")
	}
	if repo.Publish(ctx, changed, extra) == nil {
		t.Error("published changed evidence references")
	}
	changed = job
	changed.Rule = "other"
	if repo.Publish(ctx, changed, result) == nil {
		t.Error("published a different rule")
	}
	exec(`UPDATE runs SET cleanup='{}' WHERE run_id='run'`)
	if repo.Publish(ctx, job, result) == nil {
		t.Error("published without release proof")
	}
	exec(`UPDATE runs SET cleanup='{"reclaimed":true}' WHERE run_id='run'`)
	for range 2 {
		if err := repo.Publish(ctx, job, result); err != nil {
			t.Fatal(err)
		}
	}
	blocked("retry")
	exec(`INSERT INTO requests(request_id,source,operation,idem_key,request_digest,run_id,accepted_at)
 VALUES('retry','api','reevaluate','key',repeat('a',64),'run',now())`)
	retry, ok, err := repo.Begin(ctx, "retry", 3)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := repo.Publish(ctx, retry, result); err != nil {
		t.Fatal(err)
	}
	second, err := repo.FindReport(ctx, "run", "v2")
	if err != nil || second.EvaluationID != retry.ID {
		t.Fatal(second, err)
	}
	report, err := repo.FindReport(ctx, "run", "")
	if err != nil || report.Version != "v1" || report.EvaluationID != job.ID {
		t.Fatal(report, err)
	}
}
