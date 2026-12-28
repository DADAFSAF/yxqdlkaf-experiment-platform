package artifact

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestPublicationRetryAfterAmbiguousCommit(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	index := &publicationIndex{commitErr: ErrIndexCommitUnknown, persist: true}
	publisher, err := NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	spec := PublicationSpec{
		Identity: PublicationIdentity{UploadKey: "upload-1"},
		Kind:     contract.Ref{ID: "capture", Version: "v1"}, OriginalName: "test.flow",
	}
	original, err := publisher.Publish(t.Context(), spec, strings.NewReader("capture"), 10)
	if err != nil || original.Ref.ID == "" || index.writes != 1 {
		t.Fatalf("ambiguous commit could not be confirmed: %+v, %v", original, err)
	}
	// A new publisher has no in-process memory of the original operation.
	reopened, err := NewPublisher(openTestStore(t, root), index)
	if err != nil {
		t.Fatal(err)
	}
	result, err := reopened.Publish(t.Context(), spec, strings.NewReader("capture"), 10)
	if err != nil || result != original || index.writes != 1 {
		t.Fatalf("retry did not reuse the original version: %+v, %v", result, err)
	}
	if _, err := reopened.Publish(t.Context(), spec, strings.NewReader("changed"), 10); !errors.Is(err, ErrPublicationConflict) {
		t.Fatalf("same key with different contents: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, objectsDir))
	if err != nil || len(entries) != 1 {
		t.Fatalf("retry created extra bodies: %v, %v", entries, err)
	}
}

func TestPublicationKeepsBodyWhenCommitIsUnconfirmed(t *testing.T) {
	root := t.TempDir()
	index := &publicationIndex{commitErr: ErrIndexCommitUnknown}
	publisher, err := NewPublisher(openTestStore(t, root), index)
	if err != nil {
		t.Fatal(err)
	}
	spec := PublicationSpec{
		Identity: PublicationIdentity{AttemptID: "a1", OutputSlot: "capture"},
		Kind:     contract.Ref{ID: "capture", Version: "v1"},
	}
	record, err := publisher.Publish(t.Context(), spec, strings.NewReader("capture"), 10)
	if !errors.Is(err, ErrIndexCommitUnknown) || record != (Record{}) {
		t.Fatalf("publication without confirmed index: %+v, %v", record, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, objectsDir))
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".body") {
		t.Fatalf("original bytes should remain for reconciliation: %v, %v", entries, err)
	}
	lifecycle, err := NewLifecycle(publisher, &lifecycleTestIndex{})
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := lifecycle.ScanInventory(t.Context())
	if err != nil || len(inventory.Orphans) != 0 {
		t.Fatalf("unconfirmed index write was treated as an orphan: %v, %v", inventory, err)
	}
}

type publicationIndex struct {
	writes    int
	record    Record
	persist   bool
	commitErr error
}

func (i *publicationIndex) Lookup(_ context.Context, identity PublicationIdentity) (Record, error) {
	if i.record.Ref.ID == "" || i.record.Identity != identity {
		return Record{}, ErrNotIndexed
	}
	return i.record, nil
}

func (i *publicationIndex) Create(_ context.Context, record Record) (Record, error) {
	i.writes++
	record.Ref = contract.Ref{ID: "file", Version: "v1"}
	if i.persist {
		i.record = record
	}
	return record, i.commitErr
}

func TestUploadUsesRawIdentityAndCurrentAvailability(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	index := &publicationIndex{persist: true}
	publisher, err := NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	spec := PublicationSpec{ProjectID: "shop", Identity: PublicationIdentity{UploadKey: "one"}, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	calls := 0
	upload := func(data string) (Record, error) {
		return publisher.Upload(t.Context(), spec, strings.NewReader(data), 12, func(_ context.Context, _ *os.File) ([]byte, error) { calls++; return []byte("clean"), nil })
	}
	first, err := upload("secret")
	if err != nil || first.Body.SizeBytes != 5 {
		t.Fatalf("first upload: %+v %v", first, err)
	}
	spec.OriginalName = "different.flow"
	index.record.Available = false
	index.record.ExpiredForNewUse = true
	retry, err := upload("secret")
	if err != nil || retry.Ref != first.Ref || !retry.ExpiredForNewUse || retry.Available {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	if _, err := upload("other"); !errors.Is(err, ErrPublicationConflict) {
		t.Fatal(err)
	}
	spec.ProjectID = "another"
	if _, err := upload("secret"); !errors.Is(err, ErrPublicationConflict) {
		t.Fatal(err)
	}
	if _, err := upload(strings.Repeat("a", 13)); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, objectsDir))
	if err != nil || len(entries) != 1 || calls != 1 || index.writes != 1 {
		t.Fatalf("entries=%v calls=%d writes=%d err=%v", entries, calls, index.writes, err)
	}
}

type retryStateIndex struct {
	publicationIndex
	lifecycleTestIndex
}

func TestRetryRequiresDurableStateAndVerifiedRunOutput(t *testing.T) {
	for _, runtimeOutput := range []bool{false, true} {
		root := t.TempDir()
		index := &retryStateIndex{
			publicationIndex:   publicationIndex{persist: true},
			lifecycleTestIndex: lifecycleTestIndex{record: LifecycleRecord{State: Available}, changeErr: ErrIndexCommitUnknown},
		}
		publisher, err := NewPublisher(openTestStore(t, root), index)
		if err != nil {
			t.Fatal(err)
		}
		spec := PublicationSpec{Kind: contract.Ref{ID: "http-capture", Version: "v1"}, Identity: PublicationIdentity{UploadKey: "key"}}
		if runtimeOutput {
			spec.Identity = PublicationIdentity{AttemptID: "a", OutputSlot: "capture"}
		}
		calls := 0
		publish := func() (Record, error) {
			if runtimeOutput {
				return publisher.Publish(t.Context(), spec, strings.NewReader("data"), 10)
			}
			return publisher.Upload(t.Context(), spec, strings.NewReader("data"), 10, func(context.Context, *os.File) ([]byte, error) {
				calls++
				return []byte("clean"), nil
			})
		}
		first, err := publish()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, bodyPath(first.Body.Key))); err != nil {
			t.Fatal(err)
		}
		want := ErrIndexCommitUnknown
		if runtimeOutput {
			want = ErrBodyMissing
		}
		retry, err := publish()
		if !errors.Is(err, want) || retry != (Record{}) || index.writes != 1 || calls > 1 {
			t.Fatalf("runtime=%v: record=%+v err=%v writes=%d conversions=%d", runtimeOutput, retry, err, index.writes, calls)
		}
	}
}

func TestUnconfirmedUploadRetryReusesOriginalBody(t *testing.T) {
	root := t.TempDir()
	index := &publicationIndex{commitErr: ErrIndexCommitUnknown}
	publisher, err := NewPublisher(openTestStore(t, root), index)
	if err != nil {
		t.Fatal(err)
	}
	spec := PublicationSpec{ProjectID: "shop", Identity: PublicationIdentity{UploadKey: "original"}, Kind: contract.Ref{ID: "capture", Version: "v1"}}
	filters := 0
	upload := func(text, clean string) (Record, error) {
		return publisher.Upload(t.Context(), spec, strings.NewReader(text), 64, func(context.Context, *os.File) ([]byte, error) { filters++; return []byte(clean), nil })
	}
	if _, err := upload("original", "first-clean"); !errors.Is(err, ErrIndexCommitUnknown) {
		t.Fatal(err)
	}
	pending := publisher.unconfirmed[spec.Identity]
	if !pending.Body.Valid() {
		t.Fatal("original body not retained")
	}
	if _, err := upload("changed", "other-clean"); !errors.Is(err, ErrPublicationConflict) || index.writes != 1 {
		t.Fatalf("changed request entered registration: %v", err)
	}
	if _, err := upload("original", "different-filter-output"); !errors.Is(err, ErrIndexCommitUnknown) {
		t.Fatal(err)
	}
	index.commitErr, index.persist = nil, true
	got, err := upload("original", "different-filter-output")
	if err != nil || got.Body != pending.Body || len(publisher.unconfirmed) != 0 || filters != 1 {
		t.Fatalf("original body not reused or confirmed: %+v %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, objectsDir))
	if err != nil || len(entries) != 1 {
		t.Fatalf("published additional files: %v %v", entries, err)
	}
}
