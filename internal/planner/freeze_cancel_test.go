package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestFreezeCancellation(t *testing.T) {
	for _, stage := range []string{"before", "build", "before_write", "after_write"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if stage == "before" {
				cancel()
			}
			checks := 0
			store := &previewStore{save: true}
			freezer := Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) {
				checks++
				if stage == "before_write" && checks == 2 || stage == "after_write" && checks == 3 {
					cancel()
				}
				return "g1", nil
			}}
			ref, err := freezer.Preview(ctx, func(context.Context) (contract.Ref, Execution, error) {
				if stage == "before" {
					t.Fatal("built after cancellation")
				}
				if stage == "build" {
					cancel()
				}
				return contract.Ref{ID: "scene", Version: "v1"}, testExecution(), nil
			})
			want := 0
			if stage == "after_write" {
				want = 1
			}
			if !errors.Is(err, context.Canceled) || ref != (PlanRef{}) || store.writes != want {
				t.Fatalf("ref=%v err=%v writes=%d want=%d", ref, err, store.writes, want)
			}
		})
	}
}
