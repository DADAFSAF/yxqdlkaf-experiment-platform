package artifact

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type pendingRegistration struct {
	publicationIndex
	started chan struct{}
	finish  chan struct{}
}

func (i *pendingRegistration) Create(ctx context.Context, rec Record) (Record, error) {
	close(i.started)
	select {
	case <-i.finish:
		return i.publicationIndex.Create(ctx, rec)
	case <-ctx.Done():
		return Record{}, ctx.Err()
	}
}

func TestInventoryWaitsForPublication(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	index := &pendingRegistration{publicationIndex: publicationIndex{persist: true}, started: make(chan struct{}), finish: make(chan struct{})}
	pub, err := NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &lifecycleTestIndex{}
	l, err := NewLifecycle(pub, ledger)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		spec := PublicationSpec{Identity: PublicationIdentity{AttemptID: "one", OutputSlot: "capture"}, Kind: contract.Ref{ID: "traffic", Version: "v1"}}
		_, err := pub.Publish(ctx, spec, strings.NewReader("record"), 64)
		done <- err
	}()
	select {
	case <-index.started:
	case err := <-done:
		t.Fatalf("did not reach registration: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("registration stalled")
	}
	deadline, stop := context.WithTimeout(t.Context(), 25*time.Millisecond)
	report, scanErr := l.ScanInventory(deadline)
	stop()
	close(index.finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !errors.Is(scanErr, context.DeadlineExceeded) || len(report.Orphans) > 0 {
		t.Fatalf("in-flight body counted %v %v", report, scanErr)
	}
	ledger.record = LifecycleRecord{Record: index.record, State: Available}
	report, err = l.ScanInventory(t.Context())
	if err != nil || len(report.Orphans)+len(report.Missing)+len(report.Corrupt) != 0 {
		t.Fatalf("confirmed publication %v %v", report, err)
	}
}

func TestInventoryPagesAndUnavailableBodies(t *testing.T) {
	l, index := testLifecycle(t)
	root := l.publisher.bodies.root
	for n := range 260 {
		if err := root.WriteFile(bodyPath(fmt.Sprintf("%032x", n)), []byte("a"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Remove(bodyPath(index.record.Body.Key)); err != nil {
		t.Fatal(err)
	}
	for _, state := range []Availability{CleanupPending, Expired, Missing, Corrupt, Excluded, Available} {
		index.record.State = state
		report, err := l.ScanInventory(t.Context())
		if err != nil || len(report.Orphans) != 260 || len(report.Corrupt) > 0 || (state == Available && len(report.Missing) != 1) || (state != Available && len(report.Missing) != 0) {
			t.Fatalf("scan state %s: orphans=%d missing=%v err=%v", state, len(report.Orphans), report.Missing, err)
		}
	}
}

type storedUse struct{ record LifecycleRecord }

func (s storedUse) FindBoundUse(context.Context, BoundUse) (LifecycleRecord, error) {
	return s.record, nil
}

func TestVerifiedReadRecordsGap(t *testing.T) {
	for _, route := range []string{"download", "protect", "bound"} {
		t.Run(route, func(t *testing.T) {
			l, index := testLifecycle(t)
			index.record.Kind = contract.Ref{ID: "capture", Version: "v1"}
			ref := index.record.Ref
			body := index.record.Body
			if err := l.publisher.bodies.root.WriteFile(bodyPath(body.Key), []byte(strings.Repeat("x", int(body.SizeBytes))), 0600); err != nil {
				t.Fatal(err)
			}
			audit, err := l.ScanInventory(t.Context())
			if err != nil || len(audit.Corrupt) != 0 {
				t.Fatal("startup should only check type and length")
			}
			switch route {
			case "download":
				_, err = l.Open(t.Context(), ref)
			case "protect":
				_, err = l.ProtectInputs(t.Context(), map[string]contract.Ref{"x": ref})
			case "bound":
				_, err = l.OpenBound(t.Context(), storedUse{index.record}, BoundUse{RunID: "r", StepKey: "s", AttemptID: "a", OperationID: "o", Slot: "x", Ref: ref, Kind: index.record.Kind})
			}
			if !errors.Is(err, ErrIntegrity) || index.record.State != Corrupt || index.record.Body != body || len(l.readers) != 0 {
				t.Fatalf("unrecorded mismatch: %v, %v", index.record.State, err)
			}
			_, err = l.Open(t.Context(), ref)
			if state, ok := UnavailableState(err); !ok || state != Corrupt {
				t.Fatalf("reopen %v", err)
			}
		})
	}
}

func TestReadFailureDoesNotInventGap(t *testing.T) {
	l, index := testLifecycle(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.Open(ctx, index.record.Ref); !errors.Is(err, context.Canceled) || index.record.State != Available {
		t.Fatal(err)
	}
	if err := l.publisher.bodies.root.Remove(bodyPath(index.record.Body.Key)); err != nil {
		t.Fatal(err)
	}
	index.changeErr = os.ErrPermission
	_, err := l.Open(t.Context(), index.record.Ref)
	if !errors.Is(err, ErrBodyMissing) || !errors.Is(err, os.ErrPermission) || index.record.State != Available || len(l.readers) != 0 {
		t.Fatal(err)
	}
	index.changeErr = nil
	if _, err := l.Open(t.Context(), index.record.Ref); !errors.Is(err, ErrBodyMissing) || index.record.State != Missing {
		t.Fatal(err)
	}
}

func TestOriginalProducerRecheck(t *testing.T) {
	for _, state := range []Availability{Missing, Corrupt, CleanupPending, Expired, Excluded} {
		t.Run(string(state), func(t *testing.T) {
			l, index := testLifecycle(t)
			rec := &index.record
			rec.State, rec.Available = state, false
			rec.Kind = contract.Ref{ID: "summary", Version: "1"}
			rec.RequestDigest = strings.Repeat("a", 64)
			rec.Identity = PublicationIdentity{AttemptID: "attempt", OutputSlot: "summary"}
			ctx := t.Context()
			if _, err := l.Open(ctx, rec.Ref); err == nil {
				t.Fatal("ordinary read bypassed recorded gap")
			}
			blocked := func(candidate Record, want error) {
				t.Helper()
				r, err := l.OpenPublished(ctx, candidate)
				if r != nil || !errors.Is(err, want) || rec.State != state || len(l.readers) != 0 {
					t.Fatalf("read allowed or state changed: %v %v", err, rec.State)
				}
			}
			switch state {
			case Expired:
				blocked(rec.Record, ErrPastRetention)
			case CleanupPending, Excluded:
				blocked(rec.Record, ErrUnavailable)
			default:
				rec.ExpiredForNewUse = true
				blocked(rec.Record, ErrPastRetention)
				rec.ExpiredForNewUse = false
				rec.Identity = PublicationIdentity{UploadKey: "upload"}
				blocked(rec.Record, ErrUnavailable)
				rec.Identity = PublicationIdentity{AttemptID: "attempt", OutputSlot: "summary"}
				wrong := rec.Record
				wrong.Identity.AttemptID = "another"
				blocked(wrong, ErrIntegrity)
				wrong = rec.Record
				wrong.Body.SHA256 = strings.Repeat("0", 64)
				blocked(wrong, ErrIntegrity)
				index.changeErr = os.ErrPermission
				blocked(rec.Record, os.ErrPermission)
				index.changeErr = nil
				r, err := l.OpenPublished(ctx, rec.Record)
				if err != nil || rec.State != Available || l.readers[rec.Ref] != 1 {
					t.Fatalf("verified original still unavailable: %v %v", err, rec.State)
				}
				if err := r.Close(); err != nil || len(l.readers) != 0 {
					t.Fatal("failed to release recovered version", err)
				}
			}
		})
	}
}
