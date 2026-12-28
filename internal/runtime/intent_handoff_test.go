package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestIntentHandoffKeepsProtectionUntilOriginalUseConfirmed(t *testing.T) {
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	body, err := store.Publish(t.Context(), strings.NewReader("input"), 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := contract.Ref{ID: "sample", Version: "1"}
	index := &handoffIndex{record: artifact.LifecycleRecord{
		Record: artifact.Record{Ref: ref, Body: body, Available: true}, State: artifact.Available,
	}}
	publisher, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := artifact.NewLifecycle(publisher, index)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &uncertainLedger{ref: ref, body: body}
	reservation := contract.ModelReservation{First: "a", Second: "b", PerStep: 2}
	start := contract.OperationIntent{OperationID: "original", StepKey: "a", ModelReservation: &reservation, Deadline: time.Now().Add(time.Minute)}
	handoff, err := PrepareIntent(t.Context(), lifecycle, ledger, start, map[string]contract.Ref{"sample": ref})
	if err != nil {
		t.Fatal(err)
	}
	if err := handoff.Persist(t.Context()); !errors.Is(err, contract.ErrIntentCommitUnknown) {
		t.Fatalf("persist outcome %v", err)
	}
	// A caller retaining the paired reservation cannot rewrite a pending intent.
	reservation.Second = "other"
	reservation.PerStep = 100
	index.record.ExpiredForNewUse = true
	index.record.Available = false
	if confirmed, err := handoff.Confirm(t.Context()); err == nil || confirmed.OperationID() != "" {
		t.Fatalf("unconfirmed intent was handed off: %+v %v", confirmed, err)
	}
	if err := lifecycle.Cleanup(t.Context(), ref); !errors.Is(err, artifact.ErrArtifactInUse) {
		t.Fatalf("temporary input protection lost: %v", err)
	}

	ledger.confirmed = true
	index.durableUse = true
	confirmed, err := handoff.Confirm(t.Context())
	if got := confirmed.operation.ModelReservation; got == nil || got.First != "a" || got.Second != "b" || got.PerStep != 2 {
		t.Fatalf("reservation changed while awaiting confirmation: %+v", got)
	}
	if err != nil || confirmed.OperationID() != "original" || ledger.writes != 1 {
		t.Fatalf("did not confirm original operation once: %+v %v, writes %d", confirmed, err, ledger.writes)
	}
	if err := lifecycle.Cleanup(t.Context(), ref); !errors.Is(err, artifact.ErrArtifactInUse) || index.cleanupCalls != 1 {
		t.Fatalf("durable use should be sole protection now: %v, cleanup calls %d", err, index.cleanupCalls)
	}
	if _, err := handoff.Confirm(t.Context()); err == nil {
		t.Fatal("original operation was delivered twice")
	}
}

type handoffIndex struct {
	artifact.Index
	artifact.LifecycleIndex
	record       artifact.LifecycleRecord
	durableUse   bool
	cleanupCalls int
}

func (i *handoffIndex) FindLifecycle(context.Context, contract.Ref) (artifact.LifecycleRecord, error) {
	return i.record, nil
}

func (i *handoffIndex) BeginCleanup(context.Context, contract.Ref) error {
	i.cleanupCalls++
	if i.durableUse {
		return artifact.ErrArtifactInUse
	}
	return nil
}

type uncertainLedger struct {
	ref       contract.Ref
	body      artifact.Body
	writes    int
	confirmed bool
}

func (s *uncertainLedger) StoreIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error {
	s.writes++
	return contract.ErrIntentCommitUnknown
}

func (s *uncertainLedger) ConfirmIntent(_ context.Context, intent contract.OperationIntent, inputs []artifact.ProtectedInput) error {
	if len(inputs) != 1 || inputs[0] != (artifact.ProtectedInput{Slot: "sample", Ref: s.ref, Body: s.body}) ||
		intent.OperationID != "original" || !s.confirmed {
		return errors.New("original intent and uses are not confirmed")
	}
	return nil
}
