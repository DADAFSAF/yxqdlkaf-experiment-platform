package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

var (
	// ErrSubmissionConflict means the key already identifies different submission content.
	ErrSubmissionConflict = errors.New("submission key already used with different content")
	// ErrAdmissionCommitUnknown requires lookup with the original request identity.
	ErrAdmissionCommitUnknown = errors.New("run admission commit outcome unknown")
	// ErrPlanReferenceMismatch means the persisted plan does not match the admitted reference.
	ErrPlanReferenceMismatch = errors.New("saved plan reference differs from submitted plan")
)

// Submission is the request content covered by the idempotency digest.
type Submission struct {
	PlanID     string `json:"plan_id"`
	PlanDigest string `json:"plan_digest"`
	RetryOf    string `json:"retry_of,omitempty"`
}

func (s Submission) digest() (string, error) {
	body, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// Admission records the identities and time chosen by Go Runtime after its
// admission checks. The store does not acquire a runtime execution slot.
type Admission struct {
	Submission        Submission
	RunID             string
	RequestID         string
	Source            string
	IdempotencyKey    string
	PlanGeneration    string
	GroupKey          string
	Traceparent       string
	Tracestate        string
	AcceptedAt        time.Time
	ArtifactRetention time.Duration
}

// AcceptedRun is the persisted admission result, including the first request identity.
type AcceptedRun struct {
	RunID         string
	RequestID     string
	PlanID        string
	Status        string
	AcceptedAt    time.Time
	Deadline      time.Time
	StopRequested bool
}

// Runs manages persisted admission records. Initialize DB with an open PostgreSQL pool.
type Runs struct {
	// HoldTarget closes the live launch gate before a late incident commits.
	// The returned function ends the commit barrier, not the isolation.
	HoldTarget func(TaskCase) func()
	DB         *sql.DB
}

// FindAccepted checks for a previously committed submission regardless of
// the current generation. A missing key returns an error wrapping sql.ErrNoRows.
func (r Runs) FindAccepted(ctx context.Context, key string, submission Submission) (AcceptedRun, error) {
	digest, err := submission.digest()
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("digest submission: %w", err)
	}
	return findAcceptedRun(ctx, r.DB, key, digest)
}

func findAcceptedRun(ctx context.Context, db queryRower, key, expectedDigest string) (AcceptedRun, error) {
	var result AcceptedRun
	var digest string
	var original Submission
	var linked bool
	// Anchor on the request. A broken link must never look like an unused key.
	err := db.QueryRowContext(ctx, `
 SELECT q.request_id,q.request_digest,r.run_id,r.plan_id,r.status,r.accepted_at,r.run_deadline_at,
        r.stop_requested,p.digest,COALESCE(r.retry_of,''),
        q.accepted_at=r.accepted_at AND EXISTS (
          SELECT 1 FROM run_events e WHERE e.run_id=r.run_id AND e.seq=1 AND e.kind='run_accepted'
          AND e.occurred_at=r.accepted_at AND e.payload->'source_request_id'=to_jsonb(q.request_id))
 FROM requests q LEFT JOIN runs r ON r.run_id=q.run_id
 LEFT JOIN plans p ON p.plan_id=r.plan_id
 WHERE q.operation='submit' AND q.idem_key=$1`, key).
		Scan(&result.RequestID, &digest, &result.RunID, &result.PlanID, &result.Status, &result.AcceptedAt, &result.Deadline,
			&result.StopRequested, &original.PlanDigest, &original.RetryOf, &linked)
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("lookup run admission: %w", err)
	}
	original.PlanID = result.PlanID
	saved, err := original.digest()
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("verify original submission: %w", err)
	}
	if !linked || saved != digest {
		return AcceptedRun{}, errors.New("inconsistent original run admission")
	}
	if digest != expectedDigest {
		return AcceptedRun{}, ErrSubmissionConflict
	}
	result.AcceptedAt = result.AcceptedAt.UTC()
	result.Deadline = result.Deadline.UTC()
	return result, nil
}

// Accept stores the Run, original request, initial steps and first event in one
// transaction. Runtime owns generation checks, slot acquisition and recovery.
func (r Runs) Accept(ctx context.Context, admission Admission) (AcceptedRun, error) {
	if admission.IdempotencyKey == "" || admission.Submission.PlanID == "" || admission.Submission.PlanDigest == "" {
		return AcceptedRun{}, errors.New("admission requires a key, plan ID and digest")
	}
	digest, err := admission.Submission.digest()
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("digest submission: %w", err)
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("begin run admission: %w", err)
	}
	defer tx.Rollback()
	previous, err := findAcceptedRun(ctx, tx, admission.IdempotencyKey, digest)
	if !errors.Is(err, sql.ErrNoRows) {
		return previous, err
	}
	if admission.RequestID == "" || admission.RunID == "" || admission.Source == "" ||
		admission.PlanGeneration == "" || admission.AcceptedAt.IsZero() || admission.ArtifactRetention.Milliseconds() <= 0 {
		return AcceptedRun{}, errors.New("new admission requires runtime identities, generation, acceptance time and retention")
	}
	plan, err := findPlan(ctx, tx, admission.Submission.PlanID)
	if err != nil {
		return AcceptedRun{}, err
	}
	if plan.PlanRef != (planner.PlanRef{ID: admission.Submission.PlanID, Digest: admission.Submission.PlanDigest, Generation: admission.PlanGeneration}) {
		return AcceptedRun{}, ErrPlanReferenceMismatch
	}
	if src := admission.Submission.RetryOf; src != "" {
		var locked string
		if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id=$1 FOR UPDATE", src).Scan(&locked); err != nil {
			return AcceptedRun{}, retryLookupError(err)
		}
		source, err := retrySource(ctx, tx, src, "")
		if err != nil {
			return AcceptedRun{}, err
		}
		if err := MatchRetry(source, plan); err != nil {
			return AcceptedRun{}, err
		}
	}
	if !common.ValidBudgetMS(plan.Execution.BudgetMS) || len(plan.Execution.Steps) == 0 {
		return AcceptedRun{}, errors.New("plan has invalid run budget or no steps")
	}
	accepted := admission.AcceptedAt.UTC().Truncate(time.Microsecond)
	deadline := accepted.Add(time.Duration(plan.Execution.BudgetMS) * time.Millisecond)
	var xid string
	if err := insertAdmission(ctx, tx, admission, plan, digest, accepted, deadline, &xid); err != nil {
		if errors.Is(err, errAdmissionKeyTaken) {
			if rollbackErr := tx.Rollback(); rollbackErr != nil {
				return AcceptedRun{}, fmt.Errorf("rollback duplicate admission: %w", rollbackErr)
			}
			return findAcceptedRun(ctx, r.DB, admission.IdempotencyKey, digest)
		}
		return AcceptedRun{}, err
	}
	if err := tx.Commit(); err != nil {
		confirmed, lookupErr := findAcceptedRun(ctx, r.DB, admission.IdempotencyKey, digest)
		if lookupErr == nil {
			return confirmed, nil
		}
		return AcceptedRun{}, &UnconfirmedAdmission{TransactionID: xid, Cause: errors.Join(err, lookupErr)}
	}
	return AcceptedRun{RunID: admission.RunID, RequestID: admission.RequestID, PlanID: plan.ID,
		Status: runAccepted, AcceptedAt: accepted, Deadline: deadline}, nil
}

const runAccepted = "accepted"

var errAdmissionKeyTaken = errors.New("admission key taken during transaction")

func insertAdmission(ctx context.Context, tx *sql.Tx, admission Admission, plan planner.Snapshot, digest string, accepted, deadline time.Time, xid *string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO runs (run_id, plan_id, retry_of, group_key, status, accepted_at, run_deadline_at, artifact_retention_ms)
		VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),$5,$6,$7,$8)`,
		admission.RunID, plan.ID, admission.Submission.RetryOf, admission.GroupKey, runAccepted, accepted, deadline, admission.ArtifactRetention.Milliseconds())
	if err != nil {
		return fmt.Errorf("insert run: %w", err)
	}
	var id string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO requests (request_id, source, operation, idem_key, request_digest, run_id, accepted_at, traceparent, tracestate)
		VALUES ($1,$2,'submit',$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''))
		ON CONFLICT (operation, idem_key) WHERE operation = 'submit' DO NOTHING
		RETURNING request_id`, admission.RequestID, admission.Source, admission.IdempotencyKey, digest,
		admission.RunID, accepted, admission.Traceparent, admission.Tracestate).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return errAdmissionKeyTaken
	}
	if err != nil {
		return fmt.Errorf("record initial request: %w", err)
	}
	for index, step := range plan.Execution.Steps {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO step_runs (run_id, step_key, ordinal, status) VALUES ($1,$2,$3,'pending')`,
			admission.RunID, step.ID, index+1)
		if err != nil {
			return fmt.Errorf("insert initial step %q: %w", step.ID, err)
		}
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO run_events (run_id, seq, kind, occurred_at, observed_at, payload)
		VALUES ($1,1,'run_accepted',$2,$2,jsonb_build_object('source_request_id',$3::text)) RETURNING pg_current_xact_id()::text`,
		admission.RunID, accepted, admission.RequestID).Scan(xid)
	if err != nil {
		return fmt.Errorf("insert initial run event: %w", err)
	}
	return nil
}
