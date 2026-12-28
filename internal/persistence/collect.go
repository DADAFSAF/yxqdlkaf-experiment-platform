package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Independent reads have no external task handle. Keep the original Attempt
// as the event owner and the separate collect operation in the payload.
func (r Runs) RecordCollection(ctx context.Context, c contract.CollectCall) error {
	return r.appendCollection(ctx, c, "collect_requested", nil)
}

func (r Runs) ValidateCollection(ctx context.Context, c contract.CollectCall) error {
	return r.appendCollection(ctx, c, "collect_dispatched", nil)
}

func (r Runs) FinishCollection(ctx context.Context, c contract.CollectCall, result contract.CollectReceipt) error {
	if result.ID != c.ID || result.Request != c.Request {
		return ErrReceiptConflict
	}
	if result.Gap == "" {
		if !result.Read || result.Observation == nil || !result.Observation.Matches(c) {
			return ErrReceiptConflict
		}
	} else if result.Observation != nil {
		return ErrReceiptConflict
	}
	result.Missing = nil
	if result.Gap != "" {
		result.Missing = &contract.CounterWindow{Source: c.Binding.Source.ID, Version: c.Binding.Source.Version, Start: c.Start, End: c.End}
	}
	return r.appendCollection(ctx, c, "collect_result", &result)
}

func (r Runs) appendCollection(ctx context.Context, c contract.CollectCall, kind string, result *contract.CollectReceipt) error {
	if c.Action != contract.ActionCollect || c.ID == "" || c.ID == c.Original || c.Request == "" || !c.End.After(c.Start) || c.Binding.BudgetMS < 1 || c.Binding.BudgetMS > 5000 {
		return ErrReceiptConflict
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tx, err := r.beginExecutionWrite(ctx, c.Run)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var original, requested, sent, finished, duplicate bool
	err = tx.QueryRowContext(ctx, `
 SELECT EXISTS(
 SELECT 1 FROM attempts a JOIN runs r USING(run_id) JOIN step_runs s USING(run_id,step_key)
 JOIN run_events e USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.external_handle IS NOT NULL AND r.finished_at IS NULL AND NOT r.stop_requested AND s.status='running'
 AND a.intent#>'{intent,payload,observation_reader}'=$5::jsonb->'binding'
 AND e.kind='load_observation' AND e.payload->>'operation_id'=$4 AND e.payload->>'covered'='true'
 AND e.payload->'window_start'=$5::jsonb->'window_start' AND e.payload->'window_end'=$5::jsonb->'window_end'
 AND a.deadline_at >= $6),
 EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND kind='collect_requested' AND internal_request_id=$7 AND payload=$5::jsonb),
 EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND kind='collect_dispatched' AND internal_request_id=$7),
 EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND kind='collect_result' AND internal_request_id=$7),
 EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND kind='collect_requested' AND
 (internal_request_id=$7 OR payload->>'operation_id'=$5::jsonb->>'operation_id' OR
 (attempt_id=$3 AND step_key=$2 AND payload->'window_end'=$5::jsonb->'window_end')))`,
		c.Run, c.Step, c.Attempt, c.Original, string(raw), c.Deadline, c.Request).Scan(&original, &requested, &sent, &finished, &duplicate)
	if err != nil {
		return err
	}
	if finished || kind != "collect_requested" && !requested {
		return ErrReceiptConflict
	}
	var resultID string
	if result == nil {
		if !original || sent || kind == "collect_requested" && duplicate || time.Until(c.Deadline) <= 0 {
			return ErrReceiptConflict
		}
	} else {
		if result.Gap == "" && !sent {
			return ErrReceiptConflict
		}
		resultID = c.ID
		raw, err = json.Marshal(result)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id,result_id)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,$4,now(),now(),$5::jsonb,$6,NULLIF($7,'') FROM run_events WHERE run_id=$1`, c.Run, c.Step, c.Attempt, kind, string(raw), c.Request, resultID)
	if err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}

// CloseInterruptedCollections runs only during exclusive startup, before
// admission. Lost replies cannot be reconstructed by reading a later window.
func (r Runs) CloseInterruptedCollections(ctx context.Context, run string) error {
	rows, err := r.DB.QueryContext(ctx, `SELECT q.payload FROM run_events q WHERE q.run_id=$1 AND q.kind='collect_requested'
AND NOT EXISTS (SELECT 1 FROM run_events x WHERE x.run_id=q.run_id AND x.kind='collect_result' AND x.internal_request_id=q.internal_request_id) ORDER BY q.seq`, run)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []contract.CollectCall
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var call contract.CollectCall
		if json.Unmarshal(raw, &call) != nil || call.Run != run {
			return ErrReceiptConflict
		}
		pending = append(pending, call)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range pending {
		if err := r.FinishCollection(ctx, c, contract.CollectReceipt{ID: c.ID, Request: c.Request, Gap: "observation_interrupted"}); err != nil {
			return err
		}
	}
	return nil
}
