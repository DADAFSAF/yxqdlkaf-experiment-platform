package artifact

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestUnavailableVersionPreservesReadDecision(t *testing.T) {
	lifecycle, index := testLifecycle(t)
	index.record.Available = false
	for _, state := range []Availability{Missing, Corrupt, CleanupPending, Excluded, Available, "unknown"} {
		index.record.State = state
		reader, err := lifecycle.Open(t.Context(), index.record.Ref)
		if reader != nil || !errors.Is(err, ErrUnavailable) || len(lifecycle.readers) != 0 {
			t.Fatalf("%s: invalid rejected read: %v", state, err)
		}
		index.record.State = Expired
		got, known := UnavailableState(errors.Join(err, context.Canceled))
		if state == Available || state == "unknown" {
			if known || got != "" {
				t.Errorf("invented a reason for %q: %q", state, got)
			}
		} else if !known || got != state {
			t.Errorf("lost read decision %q: %q", state, got)
		}
	}
}

func TestCleanupWaitsForOpenReaderAndPersistsBeforeDelete(t *testing.T) {
	lifecycle, index := testLifecycle(t)
	ctx := t.Context()
	ref := index.record.Ref
	reader, err := lifecycle.Open(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	index.record.ExpiredForNewUse = true
	index.record.Available = false
	if _, err := lifecycle.Open(ctx, ref); !errors.Is(err, ErrPastRetention) {
		t.Fatalf("new reader after expiry: %v", err)
	}
	if err := lifecycle.Cleanup(ctx, ref); !errors.Is(err, ErrArtifactInUse) || index.begins != 0 {
		t.Fatalf("cleanup while reader holds version: %v, begins %d", err, index.begins)
	}
	content, err := io.ReadAll(reader)
	if err != nil || string(content) != "recorded bytes" {
		t.Fatalf("old reader lost bytes: %s, %v", content, err)
	}
	if err := errors.Join(reader.Close(), reader.Close()); err != nil {
		t.Fatal(err)
	}

	index.beginErr = ErrIndexCommitUnknown
	if err := lifecycle.Cleanup(ctx, ref); !errors.Is(err, ErrIndexCommitUnknown) {
		t.Fatalf("expected unknown cleanup intent, got %v", err)
	}
	assertBodyPresent(t, lifecycle, index.record.Body)

	index.beginErr = nil
	index.changeErr = errors.New("database unavailable after deletion")
	if err := lifecycle.Cleanup(ctx, ref); !errors.Is(err, index.changeErr) {
		t.Fatalf("expected failed status update, got %v", err)
	}
	if index.record.State != CleanupPending {
		t.Fatalf("cleanup intent lost: %+v", index.record)
	}
	if _, err := lifecycle.publisher.bodies.OpenVerified(ctx, index.record.Body); !errors.Is(err, ErrBodyMissing) {
		t.Fatalf("expected body removed after confirmed intent: %v", err)
	}

	index.changeErr = nil
	restarted, err := NewLifecycle(lifecycle.publisher, index)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Cleanup(ctx, ref); err != nil || index.record.State != Expired {
		t.Fatalf("recovery did not confirm expired status: %+v, %v", index.record, err)
	}
	if index.record.Ref != ref || index.record.Body.Key == "" {
		t.Fatalf("cleanup removed historical reference: %+v", index.record)
	}
}

func TestCleanupRetainsProtectedAndSeparatesUnexpectedMissing(t *testing.T) {
	lifecycle, index := testLifecycle(t)
	ref := index.record.Ref
	index.record.ExpiredForNewUse = true
	index.record.Available = false
	index.durableUse = true
	if err := lifecycle.Cleanup(t.Context(), ref); !errors.Is(err, ErrArtifactInUse) {
		t.Fatalf("cleanup ignored committed use: %v", err)
	}
	assertBodyPresent(t, lifecycle, index.record.Body)

	if err := lifecycle.Retain(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if err := lifecycle.Cleanup(t.Context(), ref); !errors.Is(err, ErrRetained) {
		t.Fatalf("cleanup ignored manual retention: %v", err)
	}

	index.durableUse = false
	index.record.Retained = false
	store := lifecycle.publisher.bodies
	path := filepath.Join(store.root.Name(), bodyPath(index.record.Body.Key))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := lifecycle.Cleanup(t.Context(), ref); !errors.Is(err, ErrBodyMissing) || index.record.State != Missing {
		t.Fatalf("unexpected missing body counted as expiry: state %s error %v", index.record.State, err)
	}
}

func assertBodyPresent(t *testing.T, lifecycle *Lifecycle, body Body) {
	t.Helper()
	reader, err := lifecycle.publisher.bodies.OpenVerified(t.Context(), body)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
}

func testLifecycle(t *testing.T) (*Lifecycle, *lifecycleTestIndex) {
	t.Helper()
	store := openTestStore(t, t.TempDir())
	body, err := store.Publish(t.Context(), strings.NewReader("recorded bytes"), 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	index := &lifecycleTestIndex{record: LifecycleRecord{
		Record: Record{Ref: contract.Ref{ID: "file", Version: "1"}, Body: body, Available: true}, State: Available,
	}}
	publisher, err := NewPublisher(store, &publicationIndex{})
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := NewLifecycle(publisher, index)
	if err != nil {
		t.Fatal(err)
	}
	return lifecycle, index
}

type lifecycleTestIndex struct {
	indexErr   error
	record     LifecycleRecord
	durableUse bool
	begins     int
	beginErr   error
	changeErr  error
}

func (i *lifecycleTestIndex) FindLifecycle(context.Context, contract.Ref) (LifecycleRecord, error) {
	return i.record, nil
}
func (i *lifecycleTestIndex) Retain(context.Context, contract.Ref) error {
	i.record.Retained = true
	return nil
}
func (i *lifecycleTestIndex) HasUnreleasedUses(context.Context, contract.Ref) (bool, error) {
	return i.durableUse, nil
}
func (i *lifecycleTestIndex) BeginCleanup(context.Context, contract.Ref) error {
	i.begins++
	if i.beginErr != nil {
		return i.beginErr
	}
	if i.durableUse {
		return ErrArtifactInUse
	}
	i.record.State = CleanupPending
	return nil
}
func (i *lifecycleTestIndex) ChangeAvailability(_ context.Context, _ contract.Ref, from, to Availability) error {
	if i.changeErr != nil {
		return i.changeErr
	}
	if i.record.State != from {
		return ErrLifecycleChanged
	}
	i.record.State = to
	return nil
}

func TestOrphanScanRequiresIndexAndDoesNotRemoveBodies(t *testing.T) {
	lifecycle, index := testLifecycle(t)
	store := lifecycle.publisher.bodies
	orphan, err := store.Publish(t.Context(), strings.NewReader("unindexed"), 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.root.Name(), objectsDir, ".upload.partial"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := lifecycle.ScanInventory(t.Context())
	if err != nil || len(result.Orphans) != 1 || result.Orphans[0] != orphan.Key || len(result.Missing)+len(result.Corrupt) != 0 {
		t.Fatalf("unexpected orphan result %v, %v", result, err)
	}
	assertBodyPresent(t, lifecycle, orphan)
	index.indexErr = errors.New("index offline")
	result, err = lifecycle.ScanInventory(t.Context())
	if !errors.Is(err, index.indexErr) || result.Orphans != nil || result.Missing != nil || result.Corrupt != nil {
		t.Fatalf("scan accepted partial evidence %v, %v", result, err)
	}
}

func (i *lifecycleTestIndex) IndexedBodyKeys(context.Context) (map[string]BodyExpectation, error) {
	if i.indexErr != nil {
		return nil, i.indexErr
	}
	return map[string]BodyExpectation{i.record.Body.Key: {Ref: i.record.Ref, State: i.record.State, SizeBytes: i.record.Body.SizeBytes}}, nil
}
