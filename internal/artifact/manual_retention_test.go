package artifact

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManualRetentionCompetesWithCleanup(t *testing.T) {
	for range 12 {
		life, index := testLifecycle(t)
		index.record.ExpiredForNewUse = true
		ref := index.record.Ref
		start := make(chan struct{})
		kept, cleaned := make(chan error, 1), make(chan error, 1)
		go func() { <-start; kept <- life.Retain(t.Context(), ref) }()
		go func() { <-start; cleaned <- life.Cleanup(t.Context(), ref) }()
		close(start)
		a, b := <-kept, <-cleaned
		if a == nil {
			if !index.record.Retained || !(errors.Is(b, ErrRetained) || errors.Is(b, ErrArtifactInUse)) {
				t.Fatalf("retain won, cleanup=%v", b)
			}
			assertBodyPresent(t, life, index.record.Body)
		} else if !errors.Is(a, ErrUnavailable) || b != nil || index.record.State != Expired || index.record.Retained {
			t.Fatalf("inconsistent result retain=%v cleanup=%v state=%s", a, b, index.record.State)
		}
	}
}
func TestManualRetentionChecksBytesAndCancellation(t *testing.T) {
	life, index := testLifecycle(t)
	ref := index.record.Ref
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := life.Retain(ctx, ref); !errors.Is(err, context.Canceled) || index.record.Retained {
		t.Fatalf("canceled retention: %v", err)
	}
	if err := os.Remove(filepath.Join(life.publisher.bodies.root.Name(), bodyPath(index.record.Body.Key))); err != nil {
		t.Fatal(err)
	}
	if err := life.Retain(t.Context(), ref); !errors.Is(err, ErrBodyMissing) || index.record.Retained || index.record.State != Missing || life.readers[ref] != 0 {
		t.Fatalf("missing body: %v", err)
	}
}
