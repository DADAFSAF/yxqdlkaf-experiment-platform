package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrArtifactInUse prevents deletion while a reader or durable consumer is active.
	ErrArtifactInUse = errors.New("artifact version is still in use")
	// ErrRetained prevents automatic deletion of a retained version.
	ErrRetained = errors.New("artifact version is retained")
	// ErrNotDue means automatic retention has not expired.
	ErrNotDue = errors.New("artifact version is not due for cleanup")
	// ErrUnavailable means metadata disallows access to the version.
	ErrUnavailable = errors.New("artifact version is unavailable")
	// ErrLifecycleChanged means the indexed state no longer matches the proposed transition.
	ErrLifecycleChanged = errors.New("artifact lifecycle state changed")
)

// Availability represents the persisted state of a file version.
type Availability string

const (
	// Available means the indexed body is expected to exist.
	Available Availability = "available"
	// CleanupPending records a confirmed intent to remove the exact body.
	CleanupPending Availability = "cleanup_pending"
	// Expired means an intended deletion has been confirmed.
	Expired Availability = "expired"
	// Missing means disappearance without a confirmed cleanup intent.
	Missing Availability = "missing"
	// Corrupt means the expected body failed verification.
	Corrupt Availability = "corrupt"
	// Excluded means the body was deliberately excluded from a backup.
	Excluded Availability = "excluded_from_backup"
)

// Keep ErrUnavailable compatible with callers that recheck live metadata.
// The report worker needs the status observed at admission, even if cleanup
// finishes before the report is published.
type unavailableVersion struct{ state Availability }

func (e unavailableVersion) Error() string { return ErrUnavailable.Error() }
func (e unavailableVersion) Unwrap() error { return ErrUnavailable }

// UnavailableState returns the persisted reason for a rejected version read.
// A generic admission failure has no proven file state.
func UnavailableState(err error) (Availability, bool) {
	var denied unavailableVersion
	if errors.As(err, &denied) {
		switch denied.state {
		case Missing, Corrupt, CleanupPending, Excluded:
			return denied.state, true
		}
	}
	return "", false
}

// LifecycleRecord includes the durable version state and the deadline decision.
type LifecycleRecord struct {
	Record
	State    Availability
	Retained bool
}

// LifecycleIndex reads state and persists previously decided lifecycle transitions.
// BeginCleanup must also protect active durable uses in the same write.
type LifecycleIndex interface {
	FindLifecycle(context.Context, contract.Ref) (LifecycleRecord, error)
	IndexedBodyKeys(context.Context) (map[string]BodyExpectation, error)
	Retain(context.Context, contract.Ref) error
	BeginCleanup(context.Context, contract.Ref) error
	HasUnreleasedUses(context.Context, contract.Ref) (bool, error)
	ChangeAvailability(context.Context, contract.Ref, Availability, Availability) error
}

// Lifecycle coordinates verified readers, retention and cleanup within the owning
// Artifact process. Use NewLifecycle once for the shared Publisher.
type Lifecycle struct {
	publisher   *Publisher
	index       LifecycleIndex
	readers     map[contract.Ref]int
	cleanupGate chan struct{}
}

// NewLifecycle shares the publisher's write gate so publication and cleanup do
// not act on the same version concurrently.
func NewLifecycle(publisher *Publisher, index LifecycleIndex) (*Lifecycle, error) {
	if publisher == nil || index == nil {
		return nil, errors.New("artifact lifecycle requires a publisher and lifecycle index")
	}
	return &Lifecycle{publisher: publisher, index: index, readers: make(map[contract.Ref]int), cleanupGate: make(chan struct{}, 1)}, nil
}

func (l *Lifecycle) enter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.publisher.writeGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Lifecycle) leave() { <-l.publisher.writeGate }

// Open protects and verifies an indexed version until the caller closes it.
func (l *Lifecycle) Open(ctx context.Context, ref contract.Ref) (io.ReadCloser, error) {
	return l.open(ctx, ref, nil)
}

// OpenPublished rechecks the exact publication before the original writer's
// workspace can be released. Cleanup must wait until the reader is closed.
func (l *Lifecycle) OpenPublished(ctx context.Context, published Record) (io.ReadCloser, error) {
	if !published.Ref.Valid() || !published.Kind.Valid() || !published.Identity.valid() || published.RequestDigest == "" {
		return nil, ErrIntegrity
	}
	return l.open(ctx, published.Ref, &published)
}

func (l *Lifecycle) open(ctx context.Context, ref contract.Ref, expected *Record) (io.ReadCloser, error) {
	record, err := l.beginRead(ctx, ref, expected != nil && expected.Identity.AttemptID != "")
	if err != nil {
		return nil, err
	}
	if expected != nil && (record.Ref != ref || record.Identity != expected.Identity ||
		record.Kind != expected.Kind || record.RequestDigest != expected.RequestDigest ||
		record.Body != expected.Body || record.ProjectID != expected.ProjectID) {
		l.endRead(ref)
		return nil, ErrIntegrity
	}
	reader, err := l.openChecked(ctx, ref, record.Body, record.State)
	if err != nil {
		l.endRead(ref)
		return nil, err
	}
	return &protectedReader{ReadCloser: reader, release: func() { l.endRead(ref) }}, nil
}

// openChecked is used while a reader protects this exact version. Only a
// confirmed absence or byte mismatch changes availability. Cancellation
// and transient storage errors are not evidence of a damaged artifact.
func (l *Lifecycle) openChecked(ctx context.Context, ref contract.Ref, body Body, from Availability) (io.ReadCloser, error) {
	reader, err := l.publisher.bodies.OpenVerified(ctx, body)
	if err == nil {
		// Only an exact producer recheck can enter with a recorded gap.
		// A failed or ambiguous state change cannot release the workspace.
		if from != Available {
			if changeErr := l.index.ChangeAvailability(ctx, ref, from, Available); changeErr != nil {
				return nil, errors.Join(changeErr, reader.Close())
			}
		}
		return reader, nil
	}
	var state Availability
	switch {
	case errors.Is(err, ErrBodyMissing):
		state = Missing
	case errors.Is(err, ErrIntegrity):
		state = Corrupt
	default:
		return nil, err
	}
	if from == state {
		return nil, err
	}
	return nil, errors.Join(err, l.index.ChangeAvailability(ctx, ref, from, state))
}

func (l *Lifecycle) beginRead(ctx context.Context, ref contract.Ref, producer bool) (LifecycleRecord, error) {
	if err := l.enter(ctx); err != nil {
		return LifecycleRecord{}, err
	}
	defer l.leave()
	record, err := l.index.FindLifecycle(ctx, ref)
	if err != nil {
		return LifecycleRecord{}, err
	}
	recheck := producer && (record.State == Missing || record.State == Corrupt)
	if record.State == Expired || (record.State == Available || recheck) && record.ExpiredForNewUse {
		return LifecycleRecord{}, ErrPastRetention
	}
	if !recheck && (record.State != Available || !record.Available) {
		return LifecycleRecord{}, unavailableVersion{state: record.State}
	}
	l.readers[ref]++
	return record, nil
}

func (l *Lifecycle) endRead(ref contract.Ref) {
	l.releaseReads([]contract.Ref{ref})
}

func (l *Lifecycle) releaseReads(refs []contract.Ref) {
	// Closing an already-open lease must release it even after cancellation.
	l.publisher.writeGate <- struct{}{}
	defer l.leave()
	for _, ref := range refs {
		l.readers[ref]--
		if l.readers[ref] == 0 {
			delete(l.readers, ref)
		}
	}
}

// Retain protects an available body from automatic cleanup.
func (l *Lifecycle) Retain(ctx context.Context, ref contract.Ref) error {
	if err := l.enter(ctx); err != nil {
		return err
	}
	record, err := l.index.FindLifecycle(ctx, ref)
	if err == nil && record.State == Available {
		// Keep cleanup out of this version without blocking unrelated writes during verification.
		l.readers[ref]++
	}
	l.leave()
	if err != nil {
		return err
	}
	if record.State != Available {
		return ErrUnavailable
	}
	defer l.endRead(ref)
	reader, err := l.openChecked(ctx, ref, record.Body, record.State)
	if err != nil {
		return err
	}
	if err := reader.Close(); err != nil {
		return err
	}
	if err := l.enter(ctx); err != nil {
		return err
	}
	defer l.leave()
	// Recheck the decision while serialized with other retainers and cleanup.
	record, err = l.index.FindLifecycle(ctx, ref)
	if err != nil {
		return err
	}
	if record.State != Available {
		return ErrUnavailable
	}
	if record.Retained {
		return nil
	}
	return l.index.Retain(ctx, ref)
}

// Cleanup handles one due version or resumes its saved cleanup intent.
// Unconfirmed index writes never trigger a physical delete.
func (l *Lifecycle) Cleanup(ctx context.Context, ref contract.Ref) error {
	// A snapshot must see either the committed cleanup intent or an intact
	// version it can protect. Ordinary downloads and publications use only enter.
	if err := l.holdCleanup(ctx); err != nil {
		return err
	}
	defer l.resumeCleanup()
	if err := l.enter(ctx); err != nil {
		return err
	}
	defer l.leave()

	record, err := l.index.FindLifecycle(ctx, ref)
	if err != nil {
		return err
	}
	if record.State == Expired {
		return nil
	}
	if record.Retained {
		return ErrRetained
	}
	if l.readers[ref] != 0 {
		return ErrArtifactInUse
	}
	switch record.State {
	case Available:
		if !record.ExpiredForNewUse {
			return ErrNotDue
		}
		if err := l.checkBeforeCleanup(ctx, ref, record.Body); err != nil {
			return err
		}
		if err := l.index.BeginCleanup(ctx, ref); err != nil {
			return err
		}
	case CleanupPending:
		active, err := l.index.HasUnreleasedUses(ctx, ref)
		if err != nil {
			return err
		}
		if active {
			return ErrArtifactInUse
		}
	default:
		return ErrUnavailable
	}
	if err := l.publisher.bodies.removeVerified(ctx, record.Body); err != nil {
		return err
	}
	return l.index.ChangeAvailability(ctx, ref, CleanupPending, Expired)
}

func (l *Lifecycle) checkBeforeCleanup(ctx context.Context, ref contract.Ref, body Body) error {
	reader, err := l.publisher.bodies.OpenVerified(ctx, body)
	switch {
	case errors.Is(err, ErrBodyMissing):
		return errors.Join(err, l.index.ChangeAvailability(ctx, ref, Available, Missing))
	case errors.Is(err, ErrIntegrity):
		return errors.Join(err, l.index.ChangeAvailability(ctx, ref, Available, Corrupt))
	case err != nil:
		return err
	default:
		return reader.Close()
	}
}

func (s *LocalStore) removeVerified(ctx context.Context, body Body) error {
	reader, err := s.OpenVerified(ctx, body)
	if errors.Is(err, ErrBodyMissing) {
		// A previous delete may have succeeded before the status update.
		return syncDirectory(s.root, objectsDir)
	}
	if err != nil {
		return err
	}
	if err := reader.Close(); err != nil {
		return fmt.Errorf("close artifact before deletion: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.root.Remove(bodyPath(body.Key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove expired artifact body: %w", err)
	}
	return syncDirectory(s.root, objectsDir)
}

type protectedReader struct {
	io.ReadCloser
	release func()
	once    sync.Once
	err     error
}

func (r *protectedReader) Close() error {
	r.once.Do(func() {
		r.err = r.ReadCloser.Close()
		r.release()
	})
	return r.err
}
