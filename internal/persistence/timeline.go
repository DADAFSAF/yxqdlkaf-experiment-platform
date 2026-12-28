package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// RunSnapshot is the committed status and initial or current step state as of LastEventSeq.
type RunSnapshot struct {
	RetryOf         string            `json:"retry_of,omitempty"`
	Started         *time.Time        `json:"started_at,omitempty"`
	Finished        *time.Time        `json:"finished_at,omitempty"`
	Released        *time.Time        `json:"slot_released_at,omitempty"`
	OpenCase        bool              `json:"open_recovery_case"`
	ID              string            `json:"run_id"`
	PlanID          string            `json:"plan_id"`
	ScenarioID      string            `json:"scenario_id"`
	ScenarioVersion string            `json:"scenario_version"`
	Status          string            `json:"status"`
	OutcomeReason   string            `json:"outcome_reason,omitempty"`
	StopRequested   bool              `json:"stop_requested"`
	AcceptedAt      time.Time         `json:"accepted_at"`
	Deadline        time.Time         `json:"run_deadline_at"`
	LastEventSeq    int64             `json:"last_event_seq"`
	Steps           []StepSnapshot    `json:"steps"`
	Attempts        []AttemptSnapshot `json:"attempts"`
}

// LoadPolicyView exposes only displayable controls from this step's frozen intent.
// Missing or malformed policies must not turn into zero thresholds on older runs.
type LoadPolicyView struct {
	WindowMS           int64 `json:"window_ms"`
	MaxAgeMS           int64 `json:"max_age_ms"`
	MissingToleranceMS int64 `json:"missing_tolerance_ms"`
	StopErrorBPS       int64 `json:"stop_error_bps"`
}

func loadPolicyView(data []byte) *LoadPolicyView {
	var c struct {
		Window  int64  `json:"windowMs"`
		Age     int64  `json:"maxAgeMs"`
		Missing *int64 `json:"missingToleranceMs"`
		Limit   int64  `json:"stopErrorBps"`
	}
	if len(data) == 0 || json.Unmarshal(data, &c) != nil || c.Window <= 0 || c.Age <= 0 || c.Missing == nil || *c.Missing < 0 || c.Limit < 1 || c.Limit > 10000 {
		return nil
	}
	return &LoadPolicyView{WindowMS: c.Window, MaxAgeMS: c.Age, MissingToleranceMS: *c.Missing, StopErrorBPS: c.Limit}
}

// StepSnapshot records the read-side step state in plan order.
type StepSnapshot struct {
	LoadPolicy  *LoadPolicyView `json:"load_policy,omitempty"`
	Ready       *time.Time      `json:"ready_at,omitempty"`
	Schedulable *time.Time      `json:"schedulable_at,omitempty"`
	Deadline    *time.Time      `json:"step_deadline_at,omitempty"`
	Target      string          `json:"target,omitempty"`
	Location    string          `json:"location,omitempty"`
	Effective   *time.Time      `json:"effective_at,omitempty"`
	Ended       *time.Time      `json:"ended_at,omitempty"`
	Key         string          `json:"step_key"`
	Status      string          `json:"status"`
	ErrorCode   string          `json:"error_code,omitempty"`
}

// AttemptSnapshot exposes attempt identity and state without a control handle.
type AttemptSnapshot struct {
	ID          string `json:"attempt_id"`
	StepKey     string `json:"step_key"`
	OperationID string `json:"operation_id"`
	Status      string `json:"status"`
}

// RunEvent is one immutable timeline item.
type RunEvent struct {
	Seq               int64
	StepKey           string
	AttemptID         string
	Kind              string
	OccurredAt        time.Time
	ObservedAt        time.Time
	InternalRequestID string
	ResultID          string
	Payload           json.RawMessage
}

// TimelinePage returns events no newer than the accompanying committed snapshot.
type TimelinePage struct {
	Snapshot RunSnapshot
	Events   []RunEvent
	HasMore  bool
}

// Timeline reads run status, steps and an incremental event page in one
// consistent database snapshot. Stream-version checks belong to the query caller.
func (r Runs) Timeline(ctx context.Context, runID string, afterSeq int64, limit int) (TimelinePage, error) {
	if runID == "" || afterSeq < 0 || limit < 1 || limit > 500 {
		return TimelinePage{}, errors.New("timeline requires a run ID, non-negative sequence and limit between 1 and 500")
	}
	tx, err := r.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return TimelinePage{}, fmt.Errorf("begin timeline read: %w", err)
	}
	defer tx.Rollback()
	snapshot, err := readRunSnapshot(ctx, tx, runID)
	if err != nil {
		return TimelinePage{}, err
	}
	snapshot.Attempts, err = readAttemptSnapshots(ctx, tx, runID)
	if err != nil {
		return TimelinePage{}, err
	}
	events, err := readRunEvents(ctx, tx, runID, afterSeq, limit+1)
	if err != nil {
		return TimelinePage{}, err
	}
	if err := tx.Commit(); err != nil {
		return TimelinePage{}, fmt.Errorf("finish timeline read: %w", err)
	}
	more := len(events) > limit
	if more {
		events = events[:limit]
	}
	return TimelinePage{Snapshot: snapshot, Events: events, HasMore: more}, nil
}

func readRunSnapshot(ctx context.Context, tx *sql.Tx, runID string) (RunSnapshot, error) {
	var snapshot RunSnapshot
	err := tx.QueryRowContext(ctx, `
		SELECT r.run_id,r.plan_id,p.scenario_id,p.scenario_version,r.status,COALESCE(r.outcome_reason,''),r.stop_requested,
			COALESCE(r.retry_of,''),r.started_at,r.finished_at,
            CASE WHEN `+originalReleaseSQL+` THEN r.slot_released_at END,
            `+pendingCaseSQL+`,
 r.accepted_at,r.run_deadline_at,COALESCE(
			(SELECT max(seq) FROM run_events WHERE run_events.run_id = r.run_id),0)
		FROM runs r JOIN plans p ON p.plan_id=r.plan_id WHERE r.run_id=$1`, runID).
		Scan(&snapshot.ID, &snapshot.PlanID, &snapshot.ScenarioID, &snapshot.ScenarioVersion, &snapshot.Status, &snapshot.OutcomeReason, &snapshot.StopRequested, &snapshot.RetryOf, &snapshot.Started, &snapshot.Finished, &snapshot.Released, &snapshot.OpenCase, &snapshot.AcceptedAt, &snapshot.Deadline, &snapshot.LastEventSeq)
	if err != nil {
		return RunSnapshot{}, fmt.Errorf("read run snapshot: %w", err)
	}
	snapshot.AcceptedAt = snapshot.AcceptedAt.UTC()
	snapshot.Deadline = snapshot.Deadline.UTC()
	rows, err := tx.QueryContext(ctx, `
		SELECT s.step_key,s.status,s.schedulable_at,s.step_deadline_at,s.ready_at,s.effective_at,s.ended_at,COALESCE(s.error_code,''),
 COALESCE(p.snapshot->'steps'->(s.ordinal-1)#>>'{target,resource_id}',''),
 COALESCE(p.snapshot->'steps'->(s.ordinal-1)#>>'{binding,location,resource_id}',''),
 CASE WHEN p.snapshot->'steps'->(s.ordinal-1)->>'id'=s.step_key
 AND p.snapshot->'steps'->(s.ordinal-1)->'capability' @> '{"id":"load.http","version":"v1"}'::jsonb
 THEN p.snapshot->'steps'->(s.ordinal-1)#>'{intent,controls}' END
 FROM step_runs s JOIN runs r USING(run_id) JOIN plans p ON r.plan_id=p.plan_id WHERE s.run_id=$1 ORDER BY s.ordinal`, runID)
	if err != nil {
		return RunSnapshot{}, fmt.Errorf("query run steps: %w", err)
	}
	defer rows.Close()
	snapshot.Steps = make([]StepSnapshot, 0)
	for rows.Next() {
		var step StepSnapshot
		var controls []byte
		if err := rows.Scan(&step.Key, &step.Status, &step.Schedulable, &step.Deadline, &step.Ready, &step.Effective, &step.Ended, &step.ErrorCode, &step.Target, &step.Location, &controls); err != nil {
			return RunSnapshot{}, fmt.Errorf("decode run step: %w", err)
		}
		step.LoadPolicy = loadPolicyView(controls)
		snapshot.Steps = append(snapshot.Steps, step)
	}
	if err := rows.Err(); err != nil {
		return RunSnapshot{}, fmt.Errorf("read run steps: %w", err)
	}
	return snapshot, nil
}

func readRunEvents(ctx context.Context, tx *sql.Tx, runID string, afterSeq int64, limit int) ([]RunEvent, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT seq, COALESCE(step_key,''), COALESCE(attempt_id,''), kind, occurred_at, observed_at,
			COALESCE(internal_request_id,''), COALESCE(result_id,''), payload
		FROM run_events WHERE run_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, runID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("query timeline events: %w", err)
	}
	defer rows.Close()
	events := make([]RunEvent, 0)
	for rows.Next() {
		var event RunEvent
		if err := rows.Scan(&event.Seq, &event.StepKey, &event.AttemptID, &event.Kind, &event.OccurredAt,
			&event.ObservedAt, &event.InternalRequestID, &event.ResultID, &event.Payload); err != nil {
			return nil, fmt.Errorf("decode timeline event: %w", err)
		}
		event.OccurredAt = event.OccurredAt.UTC()
		event.ObservedAt = event.ObservedAt.UTC()
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read timeline events: %w", err)
	}
	return events, nil
}

func readAttemptSnapshots(ctx context.Context, tx *sql.Tx, runID string) ([]AttemptSnapshot, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT a.attempt_id,a.step_key,a.operation_id,a.status FROM attempts a
		JOIN step_runs s ON s.run_id=a.run_id AND s.step_key=a.step_key
		WHERE a.run_id=$1 ORDER BY s.ordinal,a.attempt_no,a.operation_type`, runID)
	if err != nil {
		return nil, fmt.Errorf("query attempt summaries: %w", err)
	}
	defer rows.Close()
	attempts := make([]AttemptSnapshot, 0)
	for rows.Next() {
		var attempt AttemptSnapshot
		if err := rows.Scan(&attempt.ID, &attempt.StepKey, &attempt.OperationID, &attempt.Status); err != nil {
			return nil, fmt.Errorf("decode attempt summary: %w", err)
		}
		attempts = append(attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read attempt summaries: %w", err)
	}
	return attempts, nil
}
