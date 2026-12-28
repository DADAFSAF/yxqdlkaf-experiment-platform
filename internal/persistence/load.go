package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RecordLoadWindow serializes one stream with its Run. Only the most recent
// sealed window can resolve an ambiguous write, never by changing its values.
// Endpoint details stay in the private intent. Timeline readers get operation
// and source identities plus measured counts when coverage is known.
func (r Runs) RecordLoadWindow(ctx context.Context, w contract.LoadObservation) error {
	return r.recordLoadWindow(ctx, w, false)
}

// RecordLateLoadWindow retains history without creating a live observation.
// The Run lock serializes an original window and all redeliveries.
func (r Runs) RecordLateLoadWindow(ctx context.Context, w contract.LoadObservation) error {
	return r.recordLoadWindow(ctx, w, true)
}

func (r Runs) recordLoadWindow(ctx context.Context, w contract.LoadObservation, late bool) error {
	o := w.Origin
	width := w.End.Sub(w.Start)
	if w.Start.IsZero() || width <= 0 || width%time.Millisecond != 0 || w.ReceivedAt.Before(w.End) || w.Starts < 0 || w.Dropped < 0 || w.Failed < 0 || w.Responses < w.Failed {
		return errors.New("invalid load observation")
	}
	payload := map[string]any{"operation_id": o.OperationID, "source": o.Source, "metric": o.Metric,
		"window_start": w.Start.UTC(), "window_end": w.End.UTC(), "covered": w.Covered}
	if w.Covered {
		payload["responses"], payload["failed"] = w.Responses, w.Failed
		payload["starts"] = w.Starts
		payload["dropped_iterations"] = w.Dropped
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tx, err := r.beginExecutionWrite(ctx, o.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var eligible bool
	var previous string
	var same bool
	err = tx.QueryRowContext(ctx, `
 SELECT s.status='running' AND s.ended_at IS NULL AND r.finished_at IS NULL AND NOT r.stop_requested,
 COALESCE(last.payload->>'window_end',''), COALESCE(last.payload=$5::jsonb,false)
 FROM attempts a JOIN step_runs s USING(run_id,step_key) JOIN runs r USING(run_id)
 LEFT JOIN LATERAL (
 SELECT payload FROM run_events WHERE run_id=a.run_id AND step_key=a.step_key
 AND attempt_id=a.attempt_id AND kind='load_observation' ORDER BY seq DESC LIMIT 1
 ) last ON true
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.external_handle IS NOT NULL
 AND a.intent #> '{intent,payload,observation_source}'=$5::jsonb->'source'
 AND a.intent #>> '{intent,payload,metric}'=$5::jsonb->>'metric'
 AND a.intent #>> '{intent,payload,method}'=$6
 AND a.intent #>> '{intent,payload,endpoint}'=$7
 AND (a.intent #>> '{intent,payload,controls,windowMs}')::bigint=$8
 AND (a.intent #>> '{intent,recorded_at}')::timestamptz<=$9 AND a.deadline_at>=$10`,
		o.RunID, o.StepKey, o.AttemptID, o.OperationID, string(body), o.Method, o.Endpoint, width.Milliseconds(), w.Start, w.End).Scan(&eligible, &previous, &same)
	if err != nil {
		return fmt.Errorf("verify original load operation: %w", err)
	}
	if !eligible && !late {
		return ErrReceiptConflict
	}
	if same {
		return nil
	}
	kind := "load_observation"
	if late && previous == "" {
		return ErrReceiptConflict
	}
	if previous != "" {
		end, err := time.Parse(time.RFC3339Nano, previous)
		if err != nil || w.Start.Sub(end)%width != 0 || (!late && w.Start.Before(end)) || (late && w.End.After(end)) {
			return ErrReceiptConflict
		}
		if late {
			kind = "load_observation_late"
			// Only an empty aligned slot can be backfilled. A duplicate is
			// harmless, a second value for an existing interval is not.
			var overlaps, identical bool
			err = tx.QueryRowContext(ctx, `SELECT count(*)>0,coalesce(bool_and(payload=$4::jsonb),false)
                FROM run_events WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3
                AND kind IN ('load_observation','load_observation_late')
                AND (payload->>'window_start')::timestamptz < ($4::jsonb->>'window_end')::timestamptz
                AND (payload->>'window_end')::timestamptz > ($4::jsonb->>'window_start')::timestamptz`,
				o.RunID, o.StepKey, o.AttemptID, string(body)).Scan(&overlaps, &identical)
			if err != nil {
				return fmt.Errorf("check historical load window: %w", err)
			}
			if identical {
				return nil
			}
			if overlaps {
				return ErrReceiptConflict
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,$7,$4,$5,$6::jsonb
 FROM run_events WHERE run_id=$1`, o.RunID, o.StepKey, o.AttemptID, w.End, w.ReceivedAt, string(body), kind)
	if err != nil {
		return fmt.Errorf("append load observation: %w", err)
	}
	return commitExecutionWrite(tx)
}

// RecordLoadReady links first qualification to the exact sealed load window.
// It never fabricates a process inspection or changes the running operation.
func (r Runs) RecordLoadReady(ctx context.Context, w contract.LoadObservation) error {
	o := w.Origin
	tx, err := r.beginExecutionWrite(ctx, o.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seq int64
	err = tx.QueryRowContext(ctx, `SELECT e.seq FROM run_events e
 JOIN attempts a USING(run_id,step_key,attempt_id)
 JOIN step_runs s USING(run_id,step_key) JOIN runs r USING(run_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3 AND a.operation_id=$4
 AND e.kind='load_observation' AND e.payload->>'operation_id'=$4
 AND e.payload->>'window_end'=$5 AND e.payload->>'covered'='true'
 AND s.status='running' AND s.ready_at IS NULL AND s.ended_at IS NULL
 AND s.step_deadline_at>statement_timestamp() AND NOT r.stop_requested AND r.finished_at IS NULL`,
		o.RunID, o.StepKey, o.AttemptID, o.OperationID, w.End.UTC().Format(time.RFC3339Nano)).Scan(&seq)
	if err != nil {
		return fmt.Errorf("confirm original load window for readiness: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE step_runs SET ready_at=$3 WHERE run_id=$1 AND step_key=$2`, o.RunID, o.StepKey, w.ReceivedAt); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'step_ready',$4,$5,
 jsonb_build_object('operation_id',$6::text,'load_observation_seq',$7::bigint)
 FROM run_events WHERE run_id=$1`, o.RunID, o.StepKey, o.AttemptID, w.End, w.ReceivedAt, o.OperationID, seq); err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}
