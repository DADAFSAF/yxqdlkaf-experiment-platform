package evaluation

import (
	"encoding/json"
	"reflect"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// TaskComparison keeps both full group totals and the smaller matched sample.
type TaskComparison struct {
	Task       contract.Ref `json:"task"`
	Pairs      []PairResult `json:"pairs"`
	A          GroupTotals  `json:"a"`
	B          GroupTotals  `json:"b"`
	Comparable int          `json:"comparable"`
	Excluded   int          `json:"excluded"`
	Delta      *float64     `json:"pass_rate_b_minus_a,omitempty"`
}

type GroupTotals struct {
	Planned       int         `json:"planned"`
	Executed      int         `json:"executed"`
	Passed        int         `json:"passed"`
	Failed        int         `json:"failed"`
	Errors        int         `json:"evaluation_errors"`
	Unverified    int         `json:"unverified"`
	Incomplete    int         `json:"incomplete"`
	MatchedPasses int         `json:"matched_passes"`
	Rate          *float64    `json:"matched_pass_rate,omitempty"`
	ExecutionMS   MetricTotal `json:"execution_ms"`
	ModelCalls    MetricTotal `json:"model_calls"`
	MCPCalls      MetricTotal `json:"mcp_calls"`
}

type MetricTotal struct {
	Known int   `json:"known_tasks"`
	Sum   int64 `json:"known_sum"`
}

type PairResult struct {
	Repeat    int      `json:"repeat"`
	A         PairSide `json:"a"`
	B         PairSide `json:"b"`
	Condition string   `json:"condition_mismatch,omitempty"`
	Exclusion string   `json:"excluded_reason,omitempty"`
}

type PairSide struct {
	Step    string                      `json:"step_key"`
	Attempt string                      `json:"attempt_id,omitempty"`
	Profile *contract.ComparisonProfile `json:"comparison,omitempty"`
	TaskID  string                      `json:"harness_run_id,omitempty"`
	Status  string                      `json:"status"`
	Reason  string                      `json:"reason,omitempty"`
}

// FreezeComparisons joins the exact Run attempts to the plan's step keys.
// The original parameter values stay in the plan, outside the report.
func FreezeComparisons(pairs []planner.ModelPair, steps map[string]planner.ExecutionStep, attempts map[string]string) []TaskComparison {
	var results []TaskComparison
	indexes := make(map[contract.Ref]int)
	baselines := make(map[contract.Ref]planner.ModelPair)
	for _, pair := range pairs {
		if pair.Task == nil {
			continue
		}
		index, exists := indexes[*pair.Task]
		if !exists {
			index = len(results)
			indexes[*pair.Task] = index
			results = append(results, TaskComparison{Task: *pair.Task})
		}
		a, b := steps[pair.A], steps[pair.B]
		group := &results[index]
		condition := comparisonMismatch(a, b)
		if condition == "" {
			first, ok := baselines[*pair.Task]
			if !ok {
				baselines[*pair.Task] = pair
			} else if !sameTrial(steps[first.A], a) || !sameTrial(steps[first.B], b) {
				condition = "repetition_conditions_changed"
			}
		}
		group.Pairs = append(group.Pairs, PairResult{Repeat: pair.Repeat, Condition: condition,
			A: PairSide{Step: pair.A, Attempt: attempts[pair.A], Profile: a.Binding.Comparison},
			B: PairSide{Step: pair.B, Attempt: attempts[pair.B], Profile: b.Binding.Comparison}})
	}
	return results
}

func sameTrial(a, b planner.ExecutionStep) bool {
	return a.Target == b.Target && reflect.DeepEqual(a.Binding, b.Binding) && a.BudgetMS == b.BudgetMS && reflect.DeepEqual(a.Intent, b.Intent)
}

func comparisonMismatch(a, b planner.ExecutionStep) string {
	x, y := a.Binding.Comparison, b.Binding.Comparison
	switch {
	case x == nil || y == nil:
		return "missing_conditions"
	case x.Model != y.Model:
		return "model_version_changed"
	case x.Tools != y.Tools:
		return "tools_version_changed"
	case x.Environment != y.Environment:
		return "environment_changed"
	case x.ContextField != y.ContextField || a.Target != b.Target || !reflect.DeepEqual(a.Binding, b.Binding):
		return "binding_changed"
	}
	var left, right map[string]json.RawMessage
	if json.Unmarshal(a.Parameters["input"].Value, &left) != nil || json.Unmarshal(b.Parameters["input"].Value, &right) != nil {
		return "missing_input"
	}
	field := x.ContextField
	if left[field] == nil || right[field] == nil || reflect.DeepEqual(left[field], right[field]) {
		return "missing_context_contrast"
	}
	delete(left, field)
	delete(right, field)
	if !reflect.DeepEqual(left, right) {
		return "input_changed"
	}
	return ""
}

func (r *Result) evaluateComparisons() {
	if len(r.Comparisons) == 0 {
		return
	}
	type binding struct{ step, attempt string }
	checks := make(map[binding]RecordCheck, len(r.Assertions))
	for _, check := range r.Assertions {
		checks[binding{check.Step, check.AttemptID}] = check
	}
	tasks := observationsByStep(r.Remote)
	counts := make(map[string]int, len(r.Remote))
	for _, task := range r.Remote {
		counts[task.TaskID]++
	}
	addSide := func(group *GroupTotals, side *PairSide) {
		task, issue := originalObservation(tasks[side.Step], side.Attempt)
		check, ok := checks[binding{side.Step, side.Attempt}]
		if !ok {
			check = checks[binding{step: side.Step}]
		}
		group.add(side, task, check, issue)
	}
	for i := range r.Comparisons {
		group := &r.Comparisons[i]
		group.A, group.B = GroupTotals{}, GroupTotals{}
		group.Comparable, group.Excluded, group.Delta = 0, 0, nil
		for j := range group.Pairs {
			pair := &group.Pairs[j]
			addSide(&group.A, &pair.A)
			addSide(&group.B, &pair.B)
			pair.Exclusion = pair.Condition
			if pair.Exclusion == "" {
				switch {
				case !pair.A.valid():
					pair.Exclusion = "a_" + pair.A.Status
				case !pair.B.valid():
					pair.Exclusion = "b_" + pair.B.Status
				case counts[pair.A.TaskID] != 1 || counts[pair.B.TaskID] != 1 || pair.A.Attempt == pair.B.Attempt:
					pair.Exclusion = "reused_execution"
				}
			}
			if pair.Exclusion != "" {
				group.Excluded++
				continue
			}
			group.Comparable++
			if pair.A.Status == "passed" {
				group.A.MatchedPasses++
			}
			if pair.B.Status == "passed" {
				group.B.MatchedPasses++
			}
		}
		if group.Comparable > 0 {
			n := float64(group.Comparable)
			a, b := float64(group.A.MatchedPasses)/n, float64(group.B.MatchedPasses)/n
			delta := float64(group.B.MatchedPasses-group.A.MatchedPasses) / n
			group.A.Rate, group.B.Rate, group.Delta = &a, &b, &delta
		}
	}
}

func (s PairSide) valid() bool { return s.Status == "passed" || s.Status == "failed" }

func (m *MetricTotal) add(value *int64) {
	if value != nil {
		m.Known++
		m.Sum += *value
	}
}

func (g *GroupTotals) add(side *PairSide, task RemoteObservation, check RecordCheck, bindingIssue string) {
	g.Planned++
	side.TaskID = task.TaskID
	side.Status, side.Reason = check.Status, check.Reason
	if bindingIssue != "" {
		side.Status, side.Reason = "unverified", bindingIssue
		g.Unverified++
		return
	}
	if task.Facts != nil {
		g.ExecutionMS.add(task.Facts.ExecutionMS)
		g.ModelCalls.add(task.Facts.ModelCalls)
		g.MCPCalls.add(task.Facts.MCPCalls)
		if task.Facts.ExecutionMS != nil || task.Facts.WorkerExitConfirmed != nil && *task.Facts.WorkerExitConfirmed {
			g.Executed++
		}
	}
	if side.Attempt == "" || task.TaskID == "" || task.Status != "succeeded" {
		side.Status = "incomplete"
		if task.Status != "" {
			side.Reason = task.Status
		}
		g.Incomplete++
		return
	}
	if check.TaskID != task.TaskID {
		side.Status, side.Reason = "unverified", "missing_bound_assertion"
	}
	switch side.Status {
	case "passed":
		g.Passed++
	case "failed":
		g.Failed++
	case "evaluation_error":
		g.Errors++
	default:
		g.Unverified++
	}
}
