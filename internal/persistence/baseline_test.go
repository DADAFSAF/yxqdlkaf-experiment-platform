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

func TestLoadBaselineEventBounds(t *testing.T) {
	// Interleaved events are allowed. Only the six half-second samples
	// and the fault start need their own positions in the sequence.
	at := func(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
	rates := evaluation.LoadRates{WidthMS: 500, StartSeq: 14}
	rates.Before.Add(11, 0, 20)
	rates.Before.Add(13, 0, 30)
	rates.Recovery.Add(17, 1, 20)
	rates.Recovery.Add(19, 2, 30)
	r := evaluation.Result{RunStatus: "completed", Intervention: &evaluation.LoadIntervention{
		StableStart: at(1000), StableEnd: at(4000), RuleAcceptedAt: at(2000), RuleMatchedAt: at(2500),
		RemovalConfirmedAt: at(3000), LoadStopConfirmedAt: at(4100),
		RecoveryStart: at(3000), RecoveryEnd: at(4000), RequiredRecoveryMS: 1000,
		Windows: &evaluation.WindowCheck{Status: "verified", Count: 6, FirstSeq: 11, LastSeq: 19, Rates: &rates},
	}}
	for phase, failed := range map[string]int64{"before": 0, "recovery": 3} {
		b := Baseline{BaselineRef: BaselineRef{Metric: "load_error_rate_v1", Window: phase}, Start: at(500), End: at(4500)}
		valid := b
		if err := valid.measure(r); err != nil || valid.Numerator != failed || valid.Denominator != 50 {
			t.Fatalf("%s lost measured counts: %+v, %v", phase, valid, err)
		}
		rates.Recovery.First = 16
		if err := b.measure(r); err != ErrBaselineUnavailable {
			t.Fatalf("%s accepted impossible recovery sequence: %v", phase, err)
		}
		rates.Recovery.First = 17
	}
}
