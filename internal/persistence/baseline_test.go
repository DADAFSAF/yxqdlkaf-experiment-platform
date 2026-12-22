package persistence

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"testing"
	"time"
)

func TestBaselineMeasurement(t *testing.T) {
	if completeCounters([]byte(`{"replay":{"matched":1,"mismatched":0,"unknown":null,"not_sent":0}}`), "replay_match_v1") {
		t.Fatal("null counter accepted")
	}
	b := Baseline{Start: time.Unix(1, 0), End: time.Unix(2, 0)}
	b.Metric = "replay_match_v1"
	r := evaluation.Result{RunStatus: "completed", Evidence: []evaluation.EvidenceResult{{Status: "verified"}}, Replay: &evaluation.ReplayCounts{Matched: 3, Mismatched: 1}}
	if b.measure(r) != nil || b.Numerator != 3 || b.Denominator != 4 {
		t.Fatal("wrong replay denominator")
	}
	for _, x := range []evaluation.ReplayCounts{{}, {Unknown: 1, Matched: 1}, {NotSent: 1, Matched: 1}, {MissingSteps: 1, Matched: 1}} {
		r.Replay = &x
		if b.measure(r) == nil {
			t.Fatal("partial replay")
		}
	}
	b.Metric = "model_calls_v1"
	r.ModelUsage = &evaluation.ModelUsage{MeasuredTasks: 1}
	if b.measure(r) != nil || b.Numerator != 0 || b.Denominator != 1 {
		t.Fatal("verified zero")
	}
	r.ModelUsage.Held = 1
	if b.measure(r) == nil {
		t.Fatal("unresolved reservation")
	}
}
