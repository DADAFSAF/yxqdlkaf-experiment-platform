package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// Revisions of one resource share the same admission hold.
type reviewTarget struct{ authority, resource string }
type reviewJob struct {
	target reviewTarget
	check  func() error
}

// Run independent targets in bounded waves, draining issued checks before
// returning. A failed check must not suppress cleanup of another target.
func runReviewJobs(ctx context.Context, jobs []reviewJob) []error {
	const limit = 3
	results := make([]error, len(jobs))
	var lanes [][]int
	index := map[reviewTarget]int{}
	for i, j := range jobs {
		k, ok := index[j.target]
		if !ok {
			k = len(lanes)
			index[j.target] = k
			lanes = append(lanes, nil)
		}
		lanes[k] = append(lanes[k], i)
	}
	for len(lanes) > 0 && ctx.Err() == nil {
		n := min(len(lanes), limit)
		done := make(chan struct{}, n)
		for _, lane := range lanes[:n] {
			go func() {
				defer func() { done <- struct{}{} }()
				for _, i := range lane {
					if ctx.Err() != nil {
						return
					}
					results[i] = jobs[i].check()
				}
			}()
		}
		for range n {
			<-done
		}
		lanes = lanes[n:]
	}
	return results
}

func (r *TrafficRuntime) reviewPass(w *ReviewWorker, reviews []persistence.ReviewResult) error {
	var jobs []reviewJob
	targets := map[string]reviewTarget{}
	var scanErr error
	if source, ok := w.Store.(taskCaseSource); ok {
		read, cancel := context.WithTimeout(r.Parent, 2*time.Second)
		items, err := r.Gate.syncCases(read, source)
		cancel()
		scanErr = err
		if err == nil {
			for _, item := range items {
				target := reviewTarget{item.Target.Authority, item.Target.ResourceID}
				targets[item.ID] = target
				if !time.Now().Before(item.Deadline) {
					continue
				}
				jobs = append(jobs, reviewJob{target, func() error {
					ctx, finish := context.WithDeadline(r.Parent, item.Deadline)
					defer finish()
					if ctx.Err() != nil {
						return nil
					}
					return w.Recovery.checkTaskCase(ctx, source, item, item.Deadline, false)
				}})
			}
		}
	}
	automatic := len(jobs)
	var serial []persistence.ReviewResult
	for _, v := range reviews {
		target, ok := targets[v.RecoveryID]
		if !ok || v.RecoveryID == "" {
			serial = append(serial, v)
			continue
		}
		// Re-read the incident after any automatic stop before confirming it.
		jobs = append(jobs, reviewJob{target, func() error { return r.reviewOne(w, v) }})
	}
	results := runReviewJobs(r.Parent, jobs)
	for _, err := range results[:automatic] {
		if err != nil && r.ReportError != nil && r.Parent.Err() == nil {
			r.ReportError(err)
		}
	}
	failures := append(results[automatic:], scanErr)
	for _, v := range serial {
		if r.Parent.Err() != nil {
			break
		}
		failures = append(failures, r.reviewOne(w, v))
	}
	return errors.Join(failures...)
}
