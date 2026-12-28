package transport

import (
	"context"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"io"
	"testing"
)

type changedReviewIndex struct {
	artifact.Index
	artifact.LifecycleIndex
	state artifact.Availability
}

func (i *changedReviewIndex) FindLifecycle(context.Context, contract.Ref) (artifact.LifecycleRecord, error) {
	return artifact.LifecycleRecord{State: i.state}, nil
}

func TestReviewAvailabilityChangeBeforeOpen(t *testing.T) {
	ctx := t.Context()
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	source := &reviewEvidence{}
	source.file.Ref = contract.Ref{ID: "sample", Version: "1"}
	source.file.Availability = "available"
	ref := retrospective.Reference{RunID: "run", ReportID: "report", Version: "v1"}
	evidence := evaluation.Evidence{ID: "evidence", File: source.file.Ref}
	// The first lookup still says available. Admission sees a more recent state.
	idx := new(changedReviewIndex)
	publisher, err := artifact.NewPublisher(store, idx)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(publisher, idx)
	if err != nil {
		t.Fatal(err)
	}
	current := evidenceQueries{source: source, open: func(ctx context.Context, file persistence.IndexedArtifact) (io.ReadCloser, error) {
		return life.Open(ctx, file.Ref)
	}}
	for state, want := range map[artifact.Availability]string{
		artifact.Missing: "缺失", artifact.Corrupt: "损坏", artifact.CleanupPending: "清理中，删除未确认", artifact.Excluded: "未纳入本恢复点",
	} {
		idx.state = state
		if got := current.currentAvailability(ctx, ref, evidence); got != want {
			t.Errorf("%s: got %q, want %q", state, got, want)
		}
	}
}
