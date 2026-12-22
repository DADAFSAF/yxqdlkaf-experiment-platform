package persistence

import (
	"context"
	"errors"
	"fmt"
)

// UnconfirmedAdmission carries the original PostgreSQL transaction identity
// only inside the live process. It is never a key for resubmitting a Run.
type UnconfirmedAdmission struct {
	TransactionID string
	Cause         error
}

func (e *UnconfirmedAdmission) Error() string {
	return fmt.Sprintf("%v: %v", ErrAdmissionCommitUnknown, e.Cause)
}

func (e *UnconfirmedAdmission) Unwrap() []error { return []error{ErrAdmissionCommitUnknown, e.Cause} }

// ErrAdmissionRolledBack requires positive evidence that COMMIT did not take effect.
var ErrAdmissionRolledBack = errors.New("admission transaction aborted")

// ResolveAdmission checks an uncertain commit on the original writable database.
// A missing request on its own is never proof of rollback.
func (r Runs) ResolveAdmission(ctx context.Context, a Admission, xid string) (AcceptedRun, error) {
	var status string
	if err := r.DB.QueryRowContext(ctx, "SELECT COALESCE(pg_xact_status($1::xid8),'unknown')", xid).Scan(&status); err != nil {
		return AcceptedRun{}, fmt.Errorf("read admission transaction status: %w", err)
	}
	if status == "aborted" {
		return AcceptedRun{}, ErrAdmissionRolledBack
	}
	if status != "committed" {
		return AcceptedRun{}, ErrAdmissionCommitUnknown
	}
	accepted, err := r.FindAccepted(ctx, a.IdempotencyKey, a.Submission)
	if err != nil {
		return AcceptedRun{}, err
	}
	if accepted.RunID != a.RunID || accepted.RequestID != a.RequestID || accepted.PlanID != a.Submission.PlanID || accepted.Status != runAccepted {
		return AcceptedRun{}, ErrAdmissionCommitUnknown
	}
	// Wait for any in-flight cancellation writer on this Run.
	err = r.DB.QueryRowContext(ctx, "SELECT stop_requested FROM runs WHERE run_id=$1 AND status='accepted' FOR SHARE", a.RunID).Scan(&accepted.StopRequested)
	if err != nil {
		return AcceptedRun{}, fmt.Errorf("read accepted run cancellation: %w", err)
	}
	return accepted, nil
}
