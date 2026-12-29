package evaluation

import (
	"encoding/json"
	"reflect"
	"strings"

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
	TotalTokens   MetricTotal `json:"total_tokens"`
	CostUSDMicros MetricTotal `json:"cost_usd_micros"`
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
	OperationID string                      `json:"task_id,omitempty"`
	Step        string                      `json:"step_key"`
	Attempt     string                      `json:"attempt_id,omitempty"`
	Profile     *contract.ComparisonProfile `json:"comparison,omitempty"`
	TaskID      string                      `json:"harness_run_id,omitempty"`
	Status      string                      `json:"status"`
	Reason      string                      `json:"reason,omitempty"`
}

// FreezeComparisons joins the exact Run attempts to the plan's step keys.
// The original parameter values stay in the plan, outside the report.
func FreezeComparisons(pairs []planner.ModelPair, steps map[string]planner.ExecutionStep, attempts map[string]string) []TaskComparison {
	var results []TaskComparison
	indexes := make(map[contract.Ref]int)
	baselines := make(map[contract.Ref]planner.ModelPair)
	graders := make(map[string]planner.ExecutionStep)
	for _, step := range steps {
		if src := step.Binding.ScoreFrom; src != nil {
			// Step IDs differ across repeats. Compare the frozen scoring
			// conditions without changing the plan's source reference.
			copied := *src
			copied.Step = ""
			step.Binding.ScoreFrom = &copied
			graders[src.Step] = step
		}
	}
	sameGrader := func(x, y string) bool {
		a, b := graders[x], graders[y]
		return sameTrial(a, b) && reflect.DeepEqual(a.Limits, b.Limits)
	}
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
			} else if !sameTrial(steps[first.A], a) || !sameTrial(steps[first.B], b) ||
				!sameGrader(first.A, pair.A) || !sameGrader(first.B, pair.B) {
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
	case x.RequireTrace != y.RequireTrace || x.ContextField != y.ContextField || a.Target != b.Target || !reflect.DeepEqual(a.Binding, b.Binding):
		return "binding_changed"
	}
	// Compare decoded values, as sent to the tool. Model inputs contain only
	// strings, booleans and integers within the exact JSON safe range.
	var left, right map[string]any
	if json.Unmarshal(a.Parameters["input"].Value, &left) != nil || json.Unmarshal(b.Parameters["input"].Value, &right) != nil {
		return "missing_input"
	}
	field := x.ContextField
	contextA, _ := left[field].(string)
	contextB, _ := right[field].(string)
	if strings.TrimSpace(contextA) == "" || strings.TrimSpace(contextB) == "" || contextA == contextB {
		return "missing_context_contrast"
	}
	delete(left, field)
	delete(right, field)
	if !reflect.DeepEqual(left, right) {
		return "input_changed"
	}
	return ""
}

// Resolve each side once. Only the bound observations may affect both its
// totals and the check for an execution reused elsewhere in the same Run.
func (r *Result) bindComparisonSides() map[string]bool {
	type binding struct{ step, attempt string }
	checks := make(map[binding]RecordCheck, len(r.Assertions))
	for _, check := range r.Assertions {
		key := binding{check.Step, check.AttemptID}
		if _, found := checks[key]; found {
			// Conflicting checks must not select a verdict by arrival order.
			checks[key] = RecordCheck{}
			continue
		}
		checks[key] = check
	}
	tasks := observationsByStep(r.Remote)
	unpaired := r.observationsForAssertions()
	handles, attempts := make(map[string]string), make(map[string]string)
	reused := make(map[string]bool)
	claim := func(owners map[string]string, id, step string) {
		if id == "" {
			return
		}
		if other, found := owners[id]; found {
			reused[other], reused[step] = true, true
		} else {
			owners[id] = step
		}
	}
	addSide := func(group *GroupTotals, side *PairSide) {
		observations := tasks[side.Step]
		task, issue := originalObservation(observations, side.Attempt)
		attempt := side.Attempt
		if attempt == "" {
			attempt = task.AttemptID
		}
		check, ok := checks[binding{side.Step, attempt}]
		if !ok && len(observations) == 1 {
			check = checks[binding{step: side.Step}]
		}
		group.add(side, task, check, issue)
		claim(handles, task.RemoteID(), side.Step)
		claim(attempts, attempt, side.Step)
	}
	for i := range r.Comparisons {
		group := &r.Comparisons[i]
		group.A, group.B = GroupTotals{}, GroupTotals{}
		for j := range group.Pairs {
			pair := &group.Pairs[j]
			addSide(&group.A, &pair.A)
			addSide(&group.B, &pair.B)
			delete(unpaired, pair.A.Step)
			delete(unpaired, pair.B.Step)
		}
	}
	// A step outside the comparison can also claim either execution identity.
	for _, observations := range unpaired {
		for _, task := range observations {
			claim(handles, task.RemoteID(), task.Step)
			claim(attempts, task.AttemptID, task.Step)
		}
	}
	return reused
}

func (r *Result) evaluateComparisons() {
	if len(r.Comparisons) == 0 {
		return
	}
	reused := r.bindComparisonSides()
	for i := range r.Comparisons {
		group := &r.Comparisons[i]
		group.Comparable, group.Excluded, group.Delta = 0, 0, nil
		for j := range group.Pairs {
			pair := &group.Pairs[j]
			pair.Exclusion = pair.Condition
			if pair.Exclusion == "" {
				switch {
				case !pair.A.valid():
					pair.Exclusion = "a_" + pair.A.Status
				case !pair.B.valid():
					pair.Exclusion = "b_" + pair.B.Status
				case reused[pair.A.Step] || reused[pair.B.Step]:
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
	if value != nil && contract.ValidTaskMetric(*value) {
		m.Known++
		m.Sum += *value
	}
}

func (g *GroupTotals) add(side *PairSide, task RemoteObservation, check RecordCheck, bindingIssue string) {
	g.Planned++
	side.TaskID, side.OperationID = task.TaskID, task.OperationID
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
		g.TotalTokens.add(task.Facts.TotalTokens)
		g.CostUSDMicros.add(task.Facts.CostUSDMicros)
		if task.Facts.ExecutionMS != nil && contract.ValidTaskMetric(*task.Facts.ExecutionMS) ||
			task.Facts.WorkerExitConfirmed != nil && *task.Facts.WorkerExitConfirmed {
			g.Executed++
		}
	}
	if task.RemoteID() == "" || task.Status != "succeeded" {
		side.Status = "incomplete"
		if task.Status != "" {
			side.Reason = task.Status
		}
		g.Incomplete++
		return
	}
	if side.Profile != nil && side.Profile.RequireTrace && (task.Facts == nil || !contract.ValidTaskTraceID(task.Facts.TraceID)) {
		side.Status, side.Reason = "unverified", "required_trace_missing"
		g.Unverified++
		return
	}
	if check.TaskID != task.TaskID || check.OperationID != task.OperationID {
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
