package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// A missing counter is different from a measured zero. Keep the JSON names
// aligned with RecordLoadWindow, which omits counts for uncovered intervals.
type loadSample struct {
	Operation string       `json:"operation_id"`
	Source    contract.Ref `json:"source"`
	Metric    string       `json:"metric"`
	Start     time.Time    `json:"window_start"`
	End       time.Time    `json:"window_end"`
	Covered   bool         `json:"covered"`
	Starts    *int64       `json:"starts"`
	Dropped   *int64       `json:"dropped_iterations"`
	Responses *int64       `json:"responses"`
	Failed    *int64       `json:"failed"`
}

func (s loadSample) preserved(i capability.HTTPLoadIntent, operation string, observed time.Time) bool {
	if s.Start.IsZero() || !s.End.After(s.Start) || !s.Covered || s.Operation != operation || s.Source != i.Source || s.Metric != i.Metric ||
		s.Starts == nil || s.Dropped == nil || s.Responses == nil || s.Failed == nil {
		return false
	}
	w := contract.LoadObservation{Covered: true, Starts: *s.Starts, Dropped: *s.Dropped, Responses: *s.Responses, Failed: *s.Failed}
	c := i.Controls
	// PostgreSQL timestamptz stores microseconds. The JSON boundaries retain nanoseconds.
	return s.End.Sub(s.Start) == time.Duration(c.WindowMS)*time.Millisecond &&
		!observed.Before(s.End.Truncate(time.Microsecond)) && observed.Before(s.End.Add(time.Duration(c.MaxAgeMS)*time.Millisecond)) &&
		capability.ValidLoadCounts(w)
}

func (s loadSample) qualifies(i capability.HTTPLoadIntent, operation string, observed time.Time) bool {
	if !s.preserved(i, operation, observed) {
		return false
	}
	w := contract.LoadObservation{Covered: true, Starts: *s.Starts, Dropped: *s.Dropped, Responses: *s.Responses, Failed: *s.Failed}
	c := i.Controls
	return !capability.LoadLimitReached(w, c.StopErrorBPS) &&
		w.Starts >= c.MinimumWindowStarts() && w.Dropped <= c.MaxDroppedPerWindow
}

// Runtime commits a window, its independent request, dispatch and outcome
// before processing the next window on this attempt. Check that same order
// in one pass. A missing receipt must not be inferred from the load counts.
type counterProof struct {
	call contract.CollectCall
	next string
}

func (p *counterProof) accept(kind, request, result string, raw []byte) bool {
	if kind != p.next || request == "" {
		return false
	}
	switch kind {
	case "collect_requested", "collect_dispatched":
		var c contract.CollectCall
		if result != "" || json.Unmarshal(raw, &c) != nil || c.Request != request || c.ID == "" || c.ID == c.Original || c.ID == request || !c.Deadline.After(c.End) {
			return false
		}
		if kind == "collect_requested" {
			p.call.ID, p.call.Request, p.call.Deadline = c.ID, c.Request, c.Deadline
			p.next = "collect_dispatched"
		} else {
			p.next = "collect_result"
		}
		return c == p.call
	case "collect_result":
		var r contract.CollectReceipt
		p.next = ""
		return request == p.call.Request && result == p.call.ID && json.Unmarshal(raw, &r) == nil &&
			r.ID == result && r.Request == request && r.Read && r.Gap == "" && r.Missing == nil &&
			r.Observation != nil && r.Observation.Matches(p.call) && *r.Observation.Count > 0
	}
	return false
}

// checkLoadWindows re-reads the original sealed observations in the terminal
// transaction. A query error prevents commit. Missing evidence only rules out
// claims about coverage and never suppresses the cleanup report.
func checkLoadWindows(ctx context.Context, tx *sql.Tx, run string, attempts map[string]string, step planner.ExecutionStep, faultDigest string, removalSeq int64, p *evaluation.LoadIntervention) (evaluation.WindowCheck, error) {
	attempt := attempts[step.ID]
	missing := evaluation.WindowCheck{Status: "unverified"}
	if p.StableStart.IsZero() || !p.StableEnd.After(p.StableStart) || attempt == "" {
		return missing, nil
	}
	var intent capability.HTTPLoadIntent
	if err := json.Unmarshal(step.Intent, &intent); err != nil {
		return missing, err
	}
	c := intent.Controls
	width := time.Duration(c.WindowMS) * time.Millisecond
	if width <= 0 || c.StableMS <= 0 || p.StableEnd.Sub(p.StableStart) < time.Duration(c.StableMS)*time.Millisecond {
		return missing, nil
	}
	if !p.RecoveryStart.IsZero() || !p.RecoveryEnd.IsZero() {
		if p.FailureCode != "" || removalSeq <= 0 || p.RecoveryStart.Before(p.RemovalConfirmedAt) ||
			p.RecoveryStart.Before(p.StableStart) || p.RecoveryEnd.After(p.StableEnd) ||
			p.RecoveryEnd.Sub(p.RecoveryStart) != time.Duration(p.RequiredRecoveryMS)*time.Millisecond ||
			p.RecoveryStart.Sub(p.StableStart)%width != 0 || p.RecoveryEnd.Sub(p.StableStart)%width != 0 {
			return missing, nil
		}
	}
	var startSeq int64
	// The intervention boundary is the original call, not a later receipt
	// or a start from another attempt of the same step.
	if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN count(*)=1 THEN min(e.seq) ELSE 0 END
 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3 AND e.kind='execution_call_recorded'
 AND e.payload#>>'{call,action}'='start' AND e.payload#>>'{call,request_id}'=e.internal_request_id
 AND e.payload#>>'{call,run_id}'=e.run_id AND e.payload#>>'{call,step_key}'=e.step_key
 AND e.payload#>>'{call,attempt_id}'=e.attempt_id AND e.payload#>>'{call,operation_id}'=a.operation_id
 AND e.payload#>>'{call,binding_digest}'=a.binding_digest AND a.binding_digest=$4`, run, p.FaultStep, attempts[p.FaultStep], faultDigest).Scan(&startSeq); err != nil {
		return missing, err
	}
	if startSeq <= 0 || removalSeq > 0 && removalSeq <= startSeq {
		return missing, nil
	}
	independent := intent.Reader != (contract.ObservationBinding{})
	rows, err := tx.QueryContext(ctx, `SELECT e.seq,e.payload,e.observed_at,a.operation_id,e.kind,
 COALESCE(e.internal_request_id,''),COALESCE(e.result_id,'')
 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3
 AND (e.kind='load_observation' OR ($6 AND e.kind IN ('collect_requested','collect_dispatched','collect_result')))
 AND a.binding_digest=$4 AND a.intent#>'{intent,payload}'=$5::jsonb ORDER BY e.seq`,
		run, step.ID, attempt, step.Binding.ContractDigest, string(step.Intent), independent)
	if err != nil {
		return missing, err
	}
	defer rows.Close()
	next := p.StableStart
	readyAt := p.StableStart.Add(time.Duration(c.StableMS) * time.Millisecond)
	confirmedThrough := p.StableStart
	var check evaluation.WindowCheck
	var counter *counterProof
	rates := evaluation.LoadRates{StartSeq: startSeq, WidthMS: c.WindowMS}
	span := min(c.StableMS, p.RequiredRecoveryMS) / c.WindowMS * c.WindowMS
	for rows.Next() {
		var raw []byte
		var operation, kind, request, result string
		var observed time.Time
		var seq int64
		if err := rows.Scan(&seq, &raw, &observed, &operation, &kind, &request, &result); err != nil {
			return missing, err
		}
		// Later receipts cannot retroactively qualify the initial intervention.
		if seq >= startSeq && confirmedThrough.Before(readyAt) {
			return missing, rows.Close()
		}
		if kind != "load_observation" {
			if counter != nil {
				if !counter.accept(kind, request, result, raw) {
					return missing, rows.Close()
				}
				if counter.next == "" {
					confirmedThrough = next
				}
			}
			continue
		}
		if counter != nil && counter.next != "" {
			return missing, rows.Close()
		}
		counter = nil
		var s loadSample
		if json.Unmarshal(raw, &s) != nil || s.Start.IsZero() || !s.End.After(s.Start) {
			return missing, rows.Close()
		}
		if !s.End.After(p.StableStart) || !s.Start.Before(p.StableEnd) {
			continue
		}
		if !s.Start.Equal(next) || s.End.After(p.StableEnd) || !s.qualifies(intent, operation, observed) {
			return missing, rows.Close()
		}
		// Even a plausible timestamp cannot move a sealed sample past cleanup.
		if !p.RecoveryStart.IsZero() && !s.Start.Before(p.RecoveryStart) && seq <= removalSeq {
			return missing, rows.Close()
		}
		if independent {
			counter = &counterProof{next: "collect_requested", call: contract.CollectCall{
				Action: contract.ActionCollect, Binding: intent.Reader, Run: run, Step: step.ID, Attempt: attempt,
				Original: operation, Start: s.Start.UTC(), End: s.End.UTC(),
			}}
		} else {
			confirmedThrough = s.End
		}
		if check.Count == 0 {
			check.FirstSeq = seq
		}
		check.Count++
		if span > 0 {
			duration := time.Duration(span) * time.Millisecond
			if seq < startSeq && !s.End.After(p.StableStart.Add(duration)) {
				rates.Before.Add(seq, *s.Failed, *s.Responses)
			}
			if !s.Start.Before(p.RecoveryStart) && !s.End.After(p.RecoveryStart.Add(duration)) {
				rates.Recovery.Add(seq, *s.Failed, *s.Responses)
			}
		}
		check.LastSeq = seq
		next = s.End
	}
	if err := rows.Err(); err != nil {
		return missing, err
	}
	if !confirmedThrough.Equal(p.StableEnd) {
		return missing, nil
	}
	check.Status = "verified"
	if span > 0 && rates.Before.Count == span/c.WindowMS && rates.Recovery.Count == rates.Before.Count {
		check.Rates = &rates
	}
	return check, nil
}
