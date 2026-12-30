package runtime

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReviewTargets(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		entered := make(chan int, 5)
		release := make(chan struct{})
		failed := errors.New("remote timeout")
		var jobs []reviewJob
		for i, key := range []string{"A", "A", "B", "C", "D"} {
			jobs = append(jobs, reviewJob{reviewTarget{"site", key}, func() error {
				entered <- i
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				if i == 0 {
					return failed
				}
				return nil
			}})
		}
		done := make(chan []error, 1)
		go func() { done <- runReviewJobs(ctx, jobs) }()
		first := map[int]bool{}
		for range 3 {
			select {
			case i := <-entered:
				first[i] = true
			case <-ctx.Done():
				cancel()
				t.Fatal("independent targets blocked")
			}
		}
		if !first[0] || !first[2] || !first[3] {
			cancel()
			t.Fatal(first)
		}
		if interrupt {
			cancel()
		} else {
			close(release)
		}
		results := <-done
		cancel()
		if interrupt {
			if len(entered) != 0 || !errors.Is(results[0], context.Canceled) {
				t.Fatal(results)
			}
		} else if len(entered) != 2 || <-entered != 1 || <-entered != 4 || results[0] != failed {
			t.Fatal(results)
		}
	}
}
