package runtime

import (
	"context"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// ReviewStore supplies committed review requests and original Run recovery facts.
type ReviewStore interface {
	RecoveryReader
	AcceptReview(context.Context, string, string, persistence.ReviewRequest) (persistence.ReviewResult, error)
	OutstandingReviews(context.Context) ([]persistence.ReviewResult, error)
	FinishReview(context.Context, persistence.ReviewResult) error
	MarkReview(context.Context, string) error
}

// ReviewWorker coordinates bounded checks of already isolated operations.
type ReviewWorker struct {
	Store    ReviewStore
	Recovery TrafficRecovery
	Wake     chan struct{}
}

// Reconcile records a manual review and wakes the worker after acceptance.
func (r *TrafficRuntime) Reconcile(ctx context.Context, run, key string, b persistence.ReviewRequest) (persistence.ReviewResult, error) {
	if r.Reviews == nil {
		return persistence.ReviewResult{}, ErrIntakePaused
	}
	result, err := r.Reviews.Store.AcceptReview(ctx, run, key, b)
	if err == nil && result.State == "pending" {
		select {
		case r.Reviews.Wake <- struct{}{}:
		default:
		}
	}
	return result, err
}

// WatchReviews also drains committed requests whose HTTP response was lost.
func (r *TrafficRuntime) WatchReviews() {
	w := r.Reviews
	for r.Parent.Err() == nil {
		ctx, cancel := context.WithTimeout(r.Parent, 5*time.Second)
		items, err := w.Store.OutstandingReviews(ctx)
		cancel()
		if err == nil {
			err = r.reviewPass(w, items)
		}
		wake := w.Wake
		if err != nil {
			if r.Parent.Err() == nil && r.ReportError != nil {
				r.ReportError(err)
			}
			wake = nil // Preserve the storage error backoff.
		}
		// A COMMIT can succeed without returning to the caller. Re-read only
		// committed pending work, even if nobody signalled the worker.
		select {
		case <-r.Parent.Done():
			return
		case <-wake:
		case <-time.After(3 * time.Second):
		}
	}
}

func (r *TrafficRuntime) reviewOne(w *ReviewWorker, v persistence.ReviewResult) error {
	v.State = "needs_review"
	v.Gap = "original_release_unconfirmed"
	if v.RecoveryID != "" {
		return r.reviewTaskCase(w, v)
	}
	ctx, cancel := context.WithDeadline(r.Parent, v.Deadline)
	defer cancel()
	if ctx.Err() == nil {
		pending, err := w.Store.RecoverySnapshot(ctx)
		if err != nil {
			return err
		}
		for _, run := range pending {
			if run.RunID != v.Run || run.OpenRecoveryCase || run.Status != "needs_review" {
				continue
			}
			if v.Operation == "" || !run.TerminalIncomplete || run.UnreleasedResources {
				continue
			}
			if err := w.Recovery.recoverIsolated(ctx, run, v.Operation); err != nil {
				v.Gap = "original_receipt_incomplete"
			}
		}
	}
	// The deadline can also expire during the original task query. Only
	// the storage recheck below gets a separate budget, never another call.
	if ctx.Err() == context.DeadlineExceeded {
		v.Gap = "review_deadline_elapsed"
	}
	return r.verifyReview(w, v)
}

func (r *TrafficRuntime) verifyReview(w *ReviewWorker, v persistence.ReviewResult) error {
	verify, stop := context.WithTimeout(r.Parent, 5*time.Second)
	defer stop()
	pending, err := w.Store.RecoverySnapshot(verify)
	if err != nil {
		return err
	}
	for _, run := range pending {
		if run.RunID != v.Run {
			continue
		}
		if run.OpenRecoveryCase && !run.TerminalIncomplete && !run.UnreleasedResources && !run.UnreleasedInputs {
			// This review predates the new incident. The original Run's
			// release is proven, but the new target hold must stay intact.
			break // Refresh transfers isolation from the Run slot to the target.
		}
		return w.Store.FinishReview(verify, v)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slot := r.Gate.slot.Load(); slot != nil && slot.RunID() == v.Run && r.active == nil {
		r.Gate.ReleaseConfirmed(slot)
	}
	if r.Gate.slot.Load() == nil {
		if _, err := r.Gate.Refresh(verify, w.Store); err != nil {
			return err
		}
	}
	v.State = "confirmed"
	v.Gap = ""
	return w.Store.FinishReview(verify, v)
}

type caseReviewStore interface {
	taskCaseSource
	TaskCaseClosed(context.Context, persistence.ReviewResult) (bool, error)
}

// An operation can have successive incidents. A committed closure belongs
// to one incident and has no authority over the ordinary Run slot.
func (r *TrafficRuntime) reviewTaskCase(w *ReviewWorker, v persistence.ReviewResult) error {
	source, ok := w.Store.(caseReviewStore)
	if !ok {
		return persistence.ErrReceiptConflict
	}
	ctx, cancel := context.WithDeadline(r.Parent, v.Deadline)
	defer cancel()
	if ctx.Err() == nil {
		cases, err := source.OpenTaskCases(ctx)
		if err != nil {
			return err
		}
		for _, item := range cases {
			if item.ID != v.RecoveryID || item.Run != v.Run || item.Operation != v.Operation {
				continue
			}
			if err := w.Recovery.checkTaskCase(ctx, source, item, v.Deadline, true); err != nil {
				v.Gap = "original_receipt_incomplete"
			}
			break
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		v.Gap = "review_deadline_elapsed"
	}
	// Re-read even if the original check timed out or lost its response.
	// This independent window is for storage only.
	verify, stop := context.WithTimeout(r.Parent, 5*time.Second)
	defer stop()
	closed, err := source.TaskCaseClosed(verify, v)
	if err != nil {
		return err
	}
	if closed {
		v.State, v.Gap = "confirmed", ""
	}
	return w.Store.FinishReview(verify, v)
}
