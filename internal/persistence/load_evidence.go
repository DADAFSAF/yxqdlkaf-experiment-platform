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

// checkLoadWindows re-reads the original sealed observations in the terminal
// transaction. A query error prevents commit. Missing evidence only rules out
// claims about coverage and never suppresses the cleanup report.
func checkLoadWindows(ctx context.Context, tx *sql.Tx, run, attempt string, step planner.ExecutionStep, p *evaluation.LoadIntervention) (evaluation.WindowCheck, error) {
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
	if width <= 0 || c.StableMS <= 0 || p.StableEnd.Sub(p.StableStart) < time.Duration(c.StableMS)*time.Millisecond ||
		(!p.RecoveryStart.IsZero() && (p.RecoveryStart.Sub(p.StableStart)%width != 0 || p.RecoveryEnd.Sub(p.StableStart)%width != 0)) {
		return missing, nil
	}
	var startSeq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(min(seq),0) FROM run_events WHERE run_id=$1 AND step_key=$2
 AND kind='execution_call_recorded' AND payload#>>'{call,action}'='start'`, run, p.FaultStep).Scan(&startSeq); err != nil {
		return missing, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.seq,e.payload,e.observed_at,a.operation_id
 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3 AND e.kind='load_observation'
 AND a.binding_digest=$4 AND a.intent#>'{intent,payload}'=$5::jsonb ORDER BY e.seq`,
		run, step.ID, attempt, step.Binding.ContractDigest, string(step.Intent))
	if err != nil {
		return missing, err
	}
	defer rows.Close()
	next := p.StableStart
	var check evaluation.WindowCheck
	rates := evaluation.LoadRates{StartSeq: startSeq, WidthMS: c.WindowMS}
	span := min(c.StableMS, p.RequiredRecoveryMS) / c.WindowMS * c.WindowMS
	for rows.Next() {
		var raw []byte
		var operation string
		var observed time.Time
		var seq int64
		if err := rows.Scan(&seq, &raw, &observed, &operation); err != nil {
			return missing, err
		}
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
	if !next.Equal(p.StableEnd) {
		return missing, nil
	}
	check.Status = "verified"
	if span > 0 && rates.Before.Count == span/c.WindowMS && rates.Recovery.Count == rates.Before.Count {
		check.Rates = &rates
	}
	return check, nil
}
