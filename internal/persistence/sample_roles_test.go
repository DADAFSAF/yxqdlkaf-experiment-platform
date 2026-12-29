package persistence

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestSampleReportUsesOriginalBlocker(t *testing.T) {
	db := reviewRecoveryDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(t.Context(), `
 ALTER TABLE attempts ADD COLUMN request_spec jsonb;
 CREATE TABLE evidence(run_id text,step_key text,attempt_id text,evidence_id text,artifact_id text,source_ref jsonb);
 CREATE TABLE artifacts(artifact_id text,file_id text,version bigint,producer_run text,producer_step text,producer_attempt text,producer_output text);
 INSERT INTO run_events(run_id,seq,step_key,kind,payload) VALUES
 ('run',1,'first','step_finished','{"status":"skipped","result":{"skipped":true,"failure_code":"prerequisite_unavailable"},
    "blocked_by":{"step_key":"seed","input":"scope","condition":"output","error_code":"generated_partial",
    "coverage_gap":{"min_rows":8,"verified":7,"missing_keys":1},"coverage":{"keys":["private"]}}}'),
 ('run',2,'second','step_finished','{"status":"skipped","result":{"skipped":true,"failure_code":"prerequisite_unavailable"},
    "blocked_by":{"step_key":"first","condition":"after_success","error_code":"prerequisite_unavailable"}}'),
 ('run',3,'legacy','step_finished','{"status":"skipped","result":{"skipped":true,"failure_code":"prerequisite_unavailable"}}')`)
	if err != nil {
		t.Fatal(err)
	}
	plan := planner.Execution{}
	for _, id := range []string{"legacy", "second", "first"} {
		plan.Steps = append(plan.Steps, planner.ExecutionStep{ID: id, AdapterContract: contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"},
			Inputs: map[string]scenario.Source{"scope": {Step: "seed", Output: "dataset"}}})
	}
	report, _, err := trafficEvaluationInputs(t.Context(), tx, "run", true, plan)
	if err != nil || len(report.SampleChain) != 3 {
		t.Fatalf("read sample chain: %+v %v", report.SampleChain, err)
	}
	first, second, old := report.SampleChain[0], report.SampleChain[1], report.SampleChain[2]
	if first.Step != "first" || first.BlockedBy == nil || first.BlockedBy.Input != "scope" || first.BlockedBy.Shortfall == nil ||
		*first.BlockedBy.Shortfall != (contract.DatasetShortfall{MinRows: 8, Verified: 7, MissingKeys: 1}) ||
		second.BlockedBy == nil || *second.BlockedBy != (evaluation.SampleBlocker{Step: "first", ErrorCode: "prerequisite_unavailable"}) || old.BlockedBy != nil {
		t.Fatalf("lost or misattributed blocker: %+v %+v %+v", first.BlockedBy, second.BlockedBy, old.BlockedBy)
	}
	body, err := json.Marshal(first.BlockedBy)
	if err != nil || strings.Contains(string(body), "private") {
		t.Fatal("private keys must not appear in report")
	}
}

func TestFrozenSampleRoles(t *testing.T) {
	expected := scenario.Source{Step: "seed", Output: "dataset"}
	replay := planner.ExecutionStep{ID: "play", AdapterContract: contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"}, Inputs: map[string]scenario.Source{"scope": expected}}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{"left": expected, "right": {Step: "read", Output: "dataset"}}}
	second := replay
	second.ID = "parallel"
	plan := planner.Execution{Steps: []planner.ExecutionStep{diff, second, replay, {ID: "read", Capability: capability.GeneratorRef}, {ID: "seed", Capability: capability.GeneratorRef}}}
	want := map[string]string{"seed": "generation", "read": "export", "play": "replay", "parallel": "replay", "diff": "comparison"}
	if got := sampleRoles(plan, true); !maps.Equal(got, want) {
		t.Fatalf("wrong roles %v", got)
	}
	if sampleRoles(plan, false) != nil {
		t.Fatal("standalone comparison classified as replay")
	}
	delete(replay.Inputs, "scope")
	if sampleRoles(plan, true) != nil {
		t.Fatal("unscoped replay classified as a sample chain")
	}
}
