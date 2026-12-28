package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ResetTarget binds an independent post-reset verification to the original
// machine, continuous occupancy proof, frozen baseline and two distinct tasks.
type ResetTarget struct {
	PlanID                                                string `json:"-"`
	RunID, PlanDigest, BindingSHA256                      string
	Summary                                               artifact.BoundUse
	Machine, PriorProof                                   contract.Ref
	Lease, Baseline                                       planner.TargetIdentity
	ResetAttempt, ResetOperation, ResetHandle, ResetQuery string
	MountAttempt, MountOperation, MountHandle, MountQuery string
	CheckDeadline                                         time.Time
	Observation                                           contract.MountObservation
}

// ResetReadiness must come from the trusted deployment verifier. No API
// request or Infra task status can supply this post-reset attestation.
type ResetReadiness struct {
	Target                           ResetTarget
	Proof                            contract.Ref
	CheckedAt, ValidUntil            time.Time
	ContinuousBinding, ServicesReady bool
}

func (p ResetReadiness) validFor(t ResetTarget, now time.Time) bool {
	return now.Before(t.CheckDeadline) && p.Target == t && p.ContinuousBinding && p.ServicesReady && p.Proof.Valid() && p.Proof != t.PriorProof &&
		!p.CheckedAt.Before(t.Observation.CheckedAt) && !p.CheckedAt.After(now) && p.ValidUntil.After(now)
}

// ResetTarget reads a coherent snapshot without holding the Run lock while
// checking the physical machine. Release repeats the checks under that lock.
func (r Runs) ResetTarget(ctx context.Context, run string, plan planner.Snapshot) (ResetTarget, error) {
	tx, err := r.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return ResetTarget{}, err
	}
	defer tx.Rollback()
	target, err := r.resetTarget(ctx, tx, run, plan)
	if err != nil {
		return ResetTarget{}, err
	}
	return target, tx.Commit()
}

func (r Runs) resetTarget(ctx context.Context, tx *sql.Tx, run string, plan planner.Snapshot) (ResetTarget, error) {
	var t ResetTarget
	p := plan.Execution.Reset
	if p == nil || p.Route == nil || p.ExpectedMount == nil || p.ExpectedMount.RootUUID == "" {
		return t, ErrResetPending
	}
	u, err := readResetUse(ctx, tx, run)
	if err != nil {
		return t, err
	}
	attempts, err := listRecoveryAttempts(ctx, tx, run)
	if err != nil {
		return t, err
	}
	reset, mount, err := cleanupPair(plan, attempts)
	if err != nil {
		return t, err
	}
	if reset.AttemptID != u.AttemptID || reset.OperationID != u.OperationID {
		return t, ErrReceiptConflict
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT a.intent#>'{intent,payload,clearance,proof}'
 FROM attempts a JOIN runs r USING(run_id) JOIN plans p USING(plan_id)
 WHERE a.run_id=$1 AND a.attempt_id=$2 AND r.plan_id=$3 AND p.digest=$4
 AND r.status IN ('accepted','running') AND r.outcome_event_seq IS NULL AND NOT `+pendingCaseSQL+`
 AND NOT `+pendingLeaseSQL+`
 AND NOT EXISTS(SELECT 1 FROM step_runs WHERE run_id=r.run_id AND ended_at IS NULL)
 AND NOT EXISTS(SELECT 1 FROM artifact_uses WHERE run_id=r.run_id AND released_at IS NULL AND attempt_id<>a.attempt_id)`,
		run, u.AttemptID, plan.ID, plan.Digest).Scan(&raw)
	if err != nil {
		return t, errors.Join(ErrResetPending, err)
	}
	if json.Unmarshal(raw, &t.PriorProof) != nil || !t.PriorProof.Valid() {
		return t, ErrReceiptConflict
	}
	binding, err := json.Marshal(p)
	if err != nil {
		return t, err
	}
	done, _, err := r.machineCompletion(ctx, tx, reset, binding)
	if err != nil {
		return t, err
	}
	checked, issued, err := r.machineCompletion(ctx, tx, mount, binding)
	if err != nil {
		return t, err
	}
	obs := checked.Snapshot.Mount
	if obs == nil || !issued.After(done.ObservedAt) || !obs.CheckedAt.After(issued) || obs.CheckedAt.After(checked.ObservedAt) ||
		!obs.RootLVM || obs.Health != "healthy" || obs.RootUUID != p.ExpectedMount.RootUUID || obs.Status != p.ExpectedMount.MountStatus {
		return t, ErrResetPending
	}
	t.PlanID = plan.ID
	t.RunID, t.PlanDigest, t.BindingSHA256 = run, plan.Digest, p.BindingSHA256
	t.Machine, t.Lease, t.Baseline, t.Summary = p.Request.Machine, p.ExclusiveLease, p.Baseline, u
	t.ResetAttempt, t.ResetOperation, t.ResetHandle, t.ResetQuery = reset.AttemptID, reset.OperationID, reset.Handle, done.Call.RequestID
	t.MountAttempt, t.MountOperation, t.MountHandle, t.MountQuery = mount.AttemptID, mount.OperationID, mount.Handle, checked.Call.RequestID
	t.Observation, t.CheckDeadline = *obs, mount.Deadline
	return t, nil
}

func cleanupPair(plan planner.Snapshot, attempts []contract.RecoveryAttempt) (reset, mount contract.RecoveryAttempt, err error) {
	p := plan.Execution.Reset
	byStep := map[string]contract.RecoveryAttempt{}
	if len(attempts) != len(plan.Execution.Steps)+2 {
		return reset, mount, ErrResetPending
	}
	for _, a := range attempts {
		if a.IdentityConflict || !a.StartRecorded || a.NotDispatched || a.Handle == "" {
			return reset, mount, ErrReceiptConflict
		}
		if a.OperationType == "start" {
			if !a.Reclaimed || a.Status != "reclaimed" {
				return reset, mount, ErrResetPending
			}
			byStep[a.StepKey] = a
			continue
		}
		if a.StepKey != p.Request.Step || a.Provider != p.Route.Provider || a.Executor != p.Route.Executor || a.Status != "intent_recorded" {
			return reset, mount, ErrReceiptConflict
		}
		switch a.OperationType {
		case "reset":
			reset = a
		case "check_mount":
			mount = a
		default:
			return reset, mount, ErrReceiptConflict
		}
	}
	for _, step := range plan.Execution.Steps {
		a, ok := byStep[step.ID]
		if !ok || a.BindingDigest != step.Binding.ContractDigest || a.Provider != step.Binding.ProviderImplementation || a.Executor != step.Binding.ExecutorImplementation {
			return reset, mount, ErrReceiptConflict
		}
	}
	if reset.Handle == "" || mount.Handle == "" || reset.Handle == mount.Handle {
		return reset, mount, ErrReceiptConflict
	}
	return reset, mount, nil
}

func (r Runs) machineCompletion(ctx context.Context, tx *sql.Tx, a contract.RecoveryAttempt, binding []byte) (contract.ReceiptFact, time.Time, error) {
	var at time.Time
	var fact contract.ReceiptFact
	ledger := r.ResetInspector(contract.ControlCall{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID,
		Provider: a.Provider, Executor: a.Executor, BindingDigest: a.BindingDigest, Binding: binding, Handle: a.Handle, Deadline: a.Deadline, Action: contract.ActionInspect}, a.OperationType)
	if err := ledger.accepted(ctx, tx); err != nil {
		return fact, at, err
	}
	fact, err := ledger.terminalFact(ctx, tx)
	if err != nil {
		return fact, at, err
	}
	if fact.Snapshot == nil || fact.Snapshot.RemoteStatus != "ready" || fact.ObservedAt.After(a.Deadline) {
		return fact, at, ErrResetPending
	}
	if a.OperationType == "check_mount" {
		at, err = ledger.mountIssuedAt(ctx, tx)
	}
	return fact, at, err
}

// releaseReset runs inside the transaction that publishes the outcome and
// initial evaluation. Any failed guard rolls back the event and both releases.
func (r Runs) releaseReset(ctx context.Context, tx *sql.Tx, plan planner.Snapshot, proof ResetReadiness, at time.Time) error {
	t, err := r.resetTarget(ctx, tx, proof.Target.RunID, plan)
	if err != nil {
		return err
	}
	if !proof.validFor(t, at) {
		return ErrResetPending
	}
	digest, err := auditDigest(proof)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		ProofDigest  string                 `json:"proof_digest"`
		Proof        contract.Ref           `json:"proof"`
		Machine      contract.Ref           `json:"machine"`
		Baseline     planner.TargetIdentity `json:"baseline"`
		Lease        planner.TargetIdentity `json:"lease"`
		ResetAttempt string                 `json:"reset_attempt"`
		ResetQuery   string                 `json:"reset_query"`
		MountQuery   string                 `json:"mount_query"`
		CheckedAt    time.Time              `json:"checked_at"`
		ValidUntil   time.Time              `json:"valid_until"`
	}{digest, proof.Proof, t.Machine, t.Baseline, t.Lease, t.ResetAttempt, t.ResetQuery, t.MountQuery, proof.CheckedAt, proof.ValidUntil})
	if err != nil {
		return err
	}
	var seq int64
	err = tx.QueryRowContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'machine_ready',$4,$5,$6::jsonb FROM run_events WHERE run_id=$1 RETURNING seq`,
		t.RunID, plan.Execution.Reset.Request.Step, t.MountAttempt, at, proof.CheckedAt, string(payload)).Scan(&seq)
	if err != nil {
		return err
	}
	updated, err := tx.ExecContext(ctx, `UPDATE attempts SET status='reclaimed'
 WHERE run_id=$1 AND attempt_id IN ($2,$3) AND operation_type IN ('reset','check_mount') AND status='intent_recorded'`, t.RunID, t.ResetAttempt, t.MountAttempt)
	if err != nil {
		return err
	}
	if n, err := updated.RowsAffected(); err != nil || n != 2 {
		return errors.Join(ErrResetPending, err)
	}
	released, err := tx.ExecContext(ctx, `UPDATE artifact_uses SET released_at=$3,
 release_reason=jsonb_build_object('code','machine_ready','event_seq',$4::bigint,'proof_digest',$5::text)
 WHERE run_id=$1 AND attempt_id=$2 AND input_slot='summary' AND released_at IS NULL`, t.RunID, t.ResetAttempt, at, seq, digest)
	if err != nil {
		return err
	}
	if n, err := released.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrResetPending, err)
	}
	return nil
}

func confirmReleaseWindow(ctx context.Context, tx *sql.Tx, proof ResetReadiness) error {
	var now time.Time
	if err := tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return err
	}
	if !now.Before(proof.Target.CheckDeadline) || !now.Before(proof.ValidUntil) || now.Before(proof.CheckedAt.Truncate(time.Microsecond)) {
		return ErrResetPending
	}
	return nil
}
