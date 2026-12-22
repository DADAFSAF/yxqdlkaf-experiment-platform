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

// ReviewWorker serializes bounded checks of already isolated operations.
type ReviewWorker struct {
	Store    ReviewStore
	Recovery TrafficRecovery
	Wake     chan struct{}
}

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
		for _, v := range items {
			if e := r.reviewOne(w, v); e != nil {
				err = e
			}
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
	ctx, cancel := context.WithDeadline(r.Parent, v.Deadline)
	defer cancel()
	if ctx.Err() == nil {
		pending, err := w.Store.RecoverySnapshot(ctx)
		if err != nil {
			return err
		}
		for _, run := range pending {
			if run.RunID != v.Run || run.Status != "needs_review" || run.OpenRecoveryCase {
				continue
			}
			if v.Operation == "" || !run.TerminalIncomplete || run.UnreleasedResources {
				continue
			}
			if err := w.Recovery.recoverIsolated(ctx, run, v.Operation); err != nil {
				v.Gap = "original_receipt_incomplete"
			}
		}
	} else {
		v.Gap = "review_deadline_elapsed"
	}
	verify, stop := context.WithTimeout(r.Parent, 5*time.Second)
	defer stop()
	pending, err := w.Store.RecoverySnapshot(verify)
	if err != nil {
		return err
	}
	for _, run := range pending {
		if run.RunID == v.Run {
			return w.Store.FinishReview(verify, v)
		}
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
