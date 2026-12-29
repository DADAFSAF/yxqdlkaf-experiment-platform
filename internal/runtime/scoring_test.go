package runtime

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func scoringPlan(optional bool) planner.Execution {
	p := planner.Execution{ModelBudget: &planner.ModelBudget{Limit: 6, Pairs: []planner.ModelPair{{A: "a", B: "b"}}}}
	for _, id := range []string{"a", "b", "sa", "sb"} {
		s := planner.ExecutionStep{ID: id, Limits: map[string]int64{"model_calls": 2}, Binding: planner.ExecutionBinding{RecordAssertion: &contract.RecordAssertion{Field: "items"}}}
		if id == "b" {
			s.Dependencies = []scenario.Dependency{{Step: "a", Gate: scenario.AfterTerminal}}
		}
		if len(id) == 2 {
			s.Limits["model_calls"] = 1
			s.Binding.ScoreFrom = &planner.ScoreSource{Step: id[1:], Output: "records", Optional: optional}
			s.Dependencies = []scenario.Dependency{{Step: id[1:], Gate: scenario.AfterSuccess}}
		}
		p.Steps = append(p.Steps, s)
	}
	return p
}
func TestScoringPlanAndReservations(t *testing.T) {
	p := scoringPlan(false)
	if err := p.ValidateModelBudget(); err != nil {
		t.Fatal(err)
	}
	p.ModelBudget.Limit = 5
	a := newModelAllowance(p)
	if _, ok := a.reserve("a"); ok || len(a.held) != 0 || a.remaining != 5 {
		t.Fatal("partial pair")
	}
	p.ModelBudget.Limit = 6
	a = newModelAllowance(p)
	first, ok := a.reserve("a")
	if !ok || first.FirstScore != "sa" || first.SecondScore != "sb" || first.PerScore != 1 || a.remaining != 0 {
		t.Fatal("required score not reserved")
	}
	if _, ok := a.reserve("a"); !ok || a.remaining != 0 {
		t.Fatal("duplicate charge")
	}
	a.settle(persistence.TrafficCompletion{StepKey: "a", Remote: &evaluation.RemoteObservation{}})
	a.settle(persistence.TrafficCompletion{StepKey: "sa", Skipped: true})
	a.settle(persistence.TrafficCompletion{StepKey: "sa", Skipped: true})
	if a.remaining != 1 || !a.held["b"] || !a.held["sb"] {
		t.Fatal("other side released")
	}
	if b, ok := a.reserve("b"); !ok || b != first {
		t.Fatal("lost B")
	}
	if sb, ok := a.reserve("sb"); !ok || sb.Scores != "b" {
		t.Fatal("wrong score reservation")
	}
	p = scoringPlan(true)
	p.ModelBudget.Limit = 4
	a = newModelAllowance(p)
	a.reserve("a")
	if _, ok := a.reserve("sa"); ok || !a.held["b"] {
		t.Fatal("optional score borrowed B")
	}
	p.Steps[2].Dependencies = nil
	if p.ValidateModelBudget() == nil {
		t.Fatal("missing success gate accepted")
	}
	p = scoringPlan(false)
	p.Steps[3].Binding.ScoreFrom.Optional = true
	if p.ValidateModelBudget() == nil {
		t.Fatal("unequal scoring policy accepted")
	}
	p = scoringPlan(false)
	p.Steps = p.Steps[:3]
	if p.ValidateModelBudget() == nil {
		t.Fatal("one-sided scoring accepted")
	}
}
func TestScoreBindsOnlyCommittedOriginal(t *testing.T) {
	p := scoringPlan(false)
	step := p.Steps[2]
	done := map[string]persistence.TrafficCompletion{}
	if !decideDependencies(step, done, nil).waiting {
		t.Fatal("did not wait for committed evidence")
	}
	c := persistence.TrafficCompletion{RunID: "run", StepKey: "a", AttemptID: "try", Remote: &evaluation.RemoteObservation{Step: "a", OperationID: "job", Status: "succeeded", Facts: &contract.RemoteFacts{Records: &contract.RecordEvidence{Status: "available", Digest: "d"}}}}
	done["a"] = c
	if d := decideDependencies(step, done, nil); d.waiting || d.blockedBy != nil {
		t.Fatal("blocked after commit")
	}
	c.Remote.Facts.Records.Fingerprints = []string{"original"}
	evidence, ok := scoreEvidence("run", "a", c)
	if !ok {
		t.Fatal("no snapshot")
	}
	c.Remote.Facts.Records.Fingerprints[0] = "changed"
	if evidence.Records.Fingerprints[0] != "original" {
		t.Fatal("the frozen score input shared mutable records")
	}
	c.Remote.TaskID = "another"
	if _, ok := scoreEvidence("run", "a", c); ok {
		t.Fatal("two task identities accepted")
	}
	c.Remote.TaskID = ""
	c.Remote.LocalErrorCode = "task_wait_timeout"
	if _, ok := scoreEvidence("run", "a", c); ok {
		t.Fatal("late success overrode the local timeout")
	}
	c.Remote.LocalErrorCode = ""
	raw, err := capability.BindTaskScore([]byte(`{"path":"/jobs","key":"key","body":{"input":{}}}`), evidence)
	if err != nil {
		t.Fatal(err)
	}
	op := contract.OperationIntent{Payload: raw, OperationID: "score"}
	if err = capability.IdentifyHTTPTask(&op); err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Body struct {
			Key      string
			Evidence contract.ScoreEvidence `json:"score_evidence"`
		}
	}
	if json.Unmarshal(op.Payload, &spec) != nil || spec.Body.Key != "score" || spec.Body.Evidence.Attempt != "try" || spec.Body.Evidence.Records.Digest != "d" {
		t.Fatal(string(op.Payload))
	}
	if _, ok = scoreEvidence("other", "a", c); ok {
		t.Fatal("cross-run")
	}
	c.Remote.AttemptID = "old"
	if _, ok = scoreEvidence("run", "a", c); ok {
		t.Fatal("stale attempt")
	}
	c.Remote.AttemptID = ""
	c.Remote.Facts.Records.Status = "missing_output"
	if _, ok = scoreEvidence("run", "a", c); ok {
		t.Fatal("missing evidence")
	}
	c.FailureCode = "task_wait_timeout"
	c.Remote.Facts.Records.Status = "available"
	if _, ok = scoreEvidence("run", "a", c); ok {
		t.Fatal("timed out source")
	}
}
