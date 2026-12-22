package artifact

import (
	"context"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// CopyVersion copies into a private, unpublished backup volume. The original
// key is retained so the restored index can resolve it without any rewrites.
func (v *ReadOnlyVolume) CopyVersion(ctx context.Context, target *LocalStore, body Body) (err error) {
	if !isHex(body.Key, 16) || !body.Integrity.valid() {
		return ErrInvalidBody
	}
	source, err := v.store.openBody(body.Key)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	staged, err := target.stage(ctx, source, body.SizeBytes, &body.Integrity)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.root.Remove(staged.path)) }()
	staged.Key = body.Key
	_, err = target.install(ctx, staged)
	return err
}

// BackupUse belongs to one synchronous backup. BeginBackup blocks only new
// deletion decisions until Protect installs the exact snapshot's read leases.
// Always defer Close immediately after BeginBackup, including export failures.
type BackupUse struct {
	owner      *Lifecycle
	refs       []contract.Ref
	registered bool
}

func (l *Lifecycle) holdCleanup(ctx context.Context) error {
	select {
	case l.cleanupGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			l.resumeCleanup()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Lifecycle) resumeCleanup() { <-l.cleanupGate }

// BeginBackup must precede creation of the database snapshot.
func (l *Lifecycle) BeginBackup(ctx context.Context) (*BackupUse, error) {
	if err := l.holdCleanup(ctx); err != nil {
		return nil, err
	}
	return &BackupUse{owner: l}, nil
}

// Protect uses the snapshot's expiry decisions. Rechecking today's expiry
// here would drop a version that was readable when the snapshot was taken.
func (u *BackupUse) Protect(ctx context.Context, refs []contract.Ref) error {
	l := u.owner
	if l == nil || u.registered {
		return errors.New("backup registration already finished")
	}
	for _, ref := range refs {
		if !ref.Valid() {
			return ErrInvalidBody
		}
	}
	u.refs = append([]contract.Ref(nil), refs...)
	if err := l.enter(ctx); err != nil {
		return err
	}
	for _, ref := range u.refs {
		l.readers[ref]++
	}
	l.leave()
	u.registered = true
	l.resumeCleanup()
	return nil
}

// CopyVersion uses the live volume descriptor, without reopening the source by path.
func (u *BackupUse) CopyVersion(ctx context.Context, target *LocalStore, body Body) error {
	if u.owner == nil || !u.registered {
		return errors.New("unregistered backup read")
	}
	source := ReadOnlyVolume{store: u.owner.publisher.bodies}
	return source.CopyVersion(ctx, target, body)
}

// Close releases the deletion barrier or the registered reads after all
// synchronous copies have closed their source descriptors.
func (u *BackupUse) Close() {
	l := u.owner
	if l == nil {
		return
	}
	u.owner = nil
	if !u.registered {
		l.resumeCleanup()
		return
	}
	l.releaseReads(u.refs)
	u.refs = nil
}
