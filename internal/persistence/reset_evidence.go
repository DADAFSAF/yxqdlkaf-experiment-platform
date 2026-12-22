package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ResetWindows seals the actual observation set at step closure. This is a
// preservation check, not a decision about load stability or business success.
type ResetWindows struct {
	Count    int64     `json:"count"`
	FirstSeq int64     `json:"first_seq"`
	LastSeq  int64     `json:"last_seq"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Digest   string    `json:"digest"`
	Complete bool      `json:"complete"`
}

func (w ResetWindows) matches(s ResetWindows) bool {
	return w.Start.Equal(s.Start) && w.End.Equal(s.End) && w.Count == s.Count && w.FirstSeq == s.FirstSeq && w.LastSeq == s.LastSeq && w.Complete == s.Complete && w.Digest == s.Digest
}

func readResetWindows(ctx context.Context, tx *sql.Tx, run, step, attempt string) (ResetWindows, error) {
	var result ResetWindows
	var operation string
	var payload []byte
	err := tx.QueryRowContext(ctx, `SELECT operation_id,intent#>'{intent,payload}' FROM attempts
 WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_type='start'`, run, step, attempt).Scan(&operation, &payload)
	if err != nil {
		return result, err
	}
	var intent capability.HTTPLoadIntent
	if err := json.Unmarshal(payload, &intent); err != nil {
		return result, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,observed_at,payload FROM run_events
 WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND kind='load_observation' ORDER BY seq`, run, step, attempt)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	hash := sha256.New()
	complete := true
	for rows.Next() {
		var seq int64
		var observed time.Time
		var body []byte
		if err := rows.Scan(&seq, &observed, &body); err != nil {
			return result, err
		}
		fmt.Fprintf(hash, "%d:%d:%d:", seq, observed.UnixMicro(), len(body))
		hash.Write(body)
		var sample loadSample
		if json.Unmarshal(body, &sample) != nil || !sample.preserved(intent, operation, observed) ||
			result.Count > 0 && !sample.Start.Equal(result.End) {
			complete = false
		}
		if result.Count == 0 {
			result.Start = sample.Start
			result.FirstSeq = seq
		}
		result.LastSeq = seq
		result.End = sample.End
		result.Count++
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	result.Digest = hex.EncodeToString(hash.Sum(nil))
	result.Complete = complete && result.Count > 0 && result.End.Sub(result.Start) >= time.Duration(intent.Controls.StableMS)*time.Millisecond
	return result, nil
}

func sealResetWindows(ctx context.Context, tx *sql.Tx, c TrafficCompletion) error {
	var requested bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(p.snapshot#>>'{reset,request,step}'=$2,false)
 FROM runs r JOIN plans p USING(plan_id) WHERE r.run_id=$1`, c.RunID, c.StepKey).Scan(&requested)
	if err != nil || !requested {
		return err
	}
	check, err := readResetWindows(ctx, tx, c.RunID, c.StepKey, c.AttemptID)
	if err != nil {
		return err
	}
	body, err := json.Marshal(check)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'reset_windows_sealed',$4,$4,$5::jsonb FROM run_events WHERE run_id=$1`,
		c.RunID, c.StepKey, c.AttemptID, c.FinishedAt, string(body))
	return err
}

// lockResetSource rechecks producer facts under the same Run lock as the
// new intent. A successful pressure test alone cannot satisfy this check.
func lockResetSource(ctx context.Context, tx *sql.Tx, plan planner.Snapshot, source contract.RecoveryAttempt, ref contract.Ref) (ResetWindows, error) {
	var empty ResetWindows
	run := source.RunID
	attempts, err := listRecoveryAttempts(ctx, tx, run)
	if err != nil {
		return empty, err
	}
	if len(attempts) != len(plan.Execution.Steps) {
		return empty, fmt.Errorf("%w: original attempt count changed", ErrResetPending)
	}
	byStep := map[string]contract.RecoveryAttempt{}
	for _, a := range attempts {
		if a.OperationType != "start" || a.IdentityConflict || a.NotDispatched || !a.StartRecorded || !a.Reclaimed || a.Status != "reclaimed" {
			return empty, fmt.Errorf("%w: original operation is not reclaimed", ErrResetPending)
		}
		byStep[a.StepKey] = a
	}
	for _, step := range plan.Execution.Steps {
		a := byStep[step.ID]
		if a.BindingDigest != step.Binding.ContractDigest || a.Provider != step.Binding.ProviderImplementation || a.Executor != step.Binding.ExecutorImplementation {
			return empty, fmt.Errorf("%w: producer binding changed", ErrResetPending)
		}
		if step.ID == plan.Execution.Reset.Request.Step {
			if step.Capability != capability.HTTPLoadRef || a.AttemptID != source.AttemptID || a.OperationID != source.OperationID || a.Handle == "" || a.Handle != source.Handle {
				return empty, fmt.Errorf("%w: load producer identity changed", ErrResetPending)
			}
		} else if step.Capability != capability.NetworkLatencyRef {
			return empty, fmt.Errorf("%w: unsupported operation in reset scope", ErrResetPending)
		}
	}
	if err := verifySummaryCompletion(ctx, tx, TrafficCompletion{RunID: run, StepKey: source.StepKey, AttemptID: source.AttemptID, Output: ref, Slot: "summary"}); err != nil {
		return empty, err
	}
	check, err := readResetWindows(ctx, tx, run, source.StepKey, source.AttemptID)
	if err != nil {
		return empty, err
	}
	if !check.Complete {
		return empty, fmt.Errorf("%w: load observation coverage incomplete", ErrResetPending)
	}
	data, err := json.Marshal(check)
	if err != nil {
		return empty, err
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM attempts a JOIN evidence e USING(run_id,step_key,attempt_id,operation_id)
 JOIN artifacts f USING(artifact_id)
 JOIN run_events w USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND f.file_id=$4 AND f.version=$5
 AND e.source_ref->'output'=to_jsonb(f.producer_output)
 AND w.kind='reset_windows_sealed' AND w.payload=$6::jsonb AND `+inspectedLoadExitSQL+`)`,
		run, source.StepKey, source.AttemptID, ref.ID, ref.Version, string(data)).Scan(&ok)
	if err != nil {
		return empty, err
	}
	if !ok {
		return empty, fmt.Errorf("%w: sealed windows or evidence link changed", ErrResetPending)
	}
	return check, nil
}
