package artifact

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestBackupHandoffPreservesConcurrentReaders(t *testing.T) {
	l, index := testLifecycle(t)
	ref := index.record.Ref
	use, err := l.BeginBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer use.Close()
	// The snapshot barrier cannot block downloads. A cancelled deletion cannot
	// sneak in while the snapshot is still being built.
	reader, err := l.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	index.record.Available = false
	index.record.ExpiredForNewUse = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Cleanup(ctx, ref); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	refs := []contract.Ref{ref}
	if err := use.Protect(t.Context(), refs); err != nil {
		t.Fatal(err)
	}
	refs[0] = contract.Ref{}
	if err := use.Protect(t.Context(), refs); err == nil {
		t.Fatal("registered twice")
	}
	if err := l.Cleanup(t.Context(), ref); !errors.Is(err, ErrArtifactInUse) {
		t.Fatal(err)
	}
	use.Close()
	use.Close()
	if err := l.Cleanup(t.Context(), ref); !errors.Is(err, ErrArtifactInUse) {
		t.Fatal("release removed live reader", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Cleanup(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if index.begins != 1 || index.record.State != Expired {
		t.Fatal("cleanup intent count", index.begins)
	}
}

func TestBackupFailureReleasesBarrierAndReadLeases(t *testing.T) {
	l, index := testLifecycle(t)
	ref := index.record.Ref
	failed, err := l.BeginBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := failed.Protect(t.Context(), []contract.Ref{ref, {}}); err == nil {
		t.Fatal("partial registration")
	}
	failed.Close()
	active, err := l.BeginBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	if err := active.Protect(t.Context(), []contract.Ref{ref}); err != nil {
		t.Fatal(err)
	}
	index.record.Available = false
	index.record.ExpiredForNewUse = true
	if err := l.Cleanup(t.Context(), ref); !errors.Is(err, ErrArtifactInUse) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := active.CopyVersion(ctx, openTestStore(t, t.TempDir()), index.record.Body); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	active.Close()
	if err := l.Cleanup(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
}
