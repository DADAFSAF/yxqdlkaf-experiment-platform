package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// StepWindow fixes the original eligibility and budget before any executor wait.
type StepWindow struct {
	Prerequisites []StepBasis
	Eligible      time.Time
	Deadline      time.Time
}

// RecordStepWindow serializes with Run events. Only an exact replay of the
// original write can resolve a lost acknowledgement without extending time.
func (r Runs) RecordStepWindow(ctx context.Context, run, step string, w StepWindow) error {
	if w.Eligible.IsZero() || !w.Deadline.After(w.Eligible) {
		return errors.New("invalid step window")
	}
	tx, err := r.beginExecutionWrite(ctx, run)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var first, end sql.NullTime
	var status string
	var limit time.Time
	err = tx.QueryRowContext(ctx, `SELECT s.schedulable_at,s.step_deadline_at,s.status,r.run_deadline_at
 FROM step_runs s JOIN runs r USING(run_id) WHERE s.run_id=$1 AND s.step_key=$2`, run, step).Scan(&first, &end, &status, &limit)
	if err != nil {
		return fmt.Errorf("read step window: %w", err)
	}
	if status != "pending" || w.Deadline.After(limit) {
		return errors.New("step not eligible for scheduling")
	}
	basis, err := encodePrerequisites(ctx, tx, run, w.Prerequisites)
	if err != nil {
		return err
	}
	if first.Valid || end.Valid {
		if first.Valid && end.Valid && first.Time.Equal(w.Eligible) && end.Time.Equal(w.Deadline) {
			var same bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(payload->'prerequisites','[]'::jsonb)=$3::jsonb FROM run_events WHERE run_id=$1 AND step_key=$2 AND kind='step_schedulable'`, run, step, basis).Scan(&same); err != nil {
				return err
			}
			if !same {
				return ErrReceiptConflict
			}
			return nil
		}
		return errors.New("step window already fixed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE step_runs SET schedulable_at=$3,step_deadline_at=$4 WHERE run_id=$1 AND step_key=$2`, run, step, w.Eligible, w.Deadline); err != nil {
		return fmt.Errorf("record step window: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,'step_schedulable',$3,$3,jsonb_build_object('step_deadline_at',$4::timestamptz,'prerequisites',$5::jsonb)
 FROM run_events WHERE run_id=$1`, run, step, w.Eligible, w.Deadline, basis); err != nil {
		return fmt.Errorf("append step window: %w", err)
	}
	return commitExecutionWrite(tx)
}
