package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrNotIndexed means a committed record does not exist for the identity.
	ErrNotIndexed = errors.New("artifact publication is not indexed")
	// ErrPastRetention means the version can be traced but cannot enter new use.
	ErrPastRetention = errors.New("artifact retention period has ended")
	// ErrIndexCommitUnknown means the registration outcome could not be established.
	ErrIndexCommitUnknown = errors.New("artifact index commit outcome unknown")
	// ErrPublicationConflict means the identity already owns a different publication.
	ErrPublicationConflict = errors.New("artifact publication identity has different content")
)

// PublicationIdentity distinguishes upload retry identity from runtime output identity.
type PublicationIdentity struct {
	UploadKey  string
	AttemptID  string
	OutputSlot string
	FactID     string
}

func (i PublicationIdentity) valid() bool {
	if i.UploadKey != "" {
		return i.AttemptID == "" && i.OutputSlot == "" && i.FactID == ""
	}
	return i.AttemptID != "" && i.OutputSlot != ""
}

// PublicationSpec describes the version and source to register. UploadIntegrity
// may describe the original upload when a trusted caller has transformed its bytes.
type PublicationSpec struct {
	ProjectID       string
	SourceRef       contract.Ref
	Identity        PublicationIdentity
	Kind            contract.Ref
	FileID          string
	OriginalName    string
	UploadIntegrity *Integrity
	ReportedRows    *int
}

// Record is the index entry joining a public artifact reference to a body.
// An unavailable record still reserves its publication identity.
type Record struct {
	ReportedRows     *int
	SourceRef        contract.Ref
	ProjectID        string
	Ref              contract.Ref
	Identity         PublicationIdentity
	Kind             contract.Ref
	RequestedFileID  string
	OriginalName     string
	RequestDigest    string
	Body             Body
	Available        bool
	ExpiredForNewUse bool
}

// Index allocates a version and registers the immutable record atomically.
// Create must never overwrite a publication identity and must return
// ErrIndexCommitUnknown if it cannot prove whether registration committed.
type Index interface {
	Lookup(context.Context, PublicationIdentity) (Record, error)
	Create(context.Context, Record) (Record, error)
}

// Publisher coordinates publication and indexing for a single owning process.
// Use NewPublisher and share it among all runtime and upload callers.
type Publisher struct {
	bodies      *LocalStore
	index       Index
	writeGate   chan struct{}
	unconfirmed map[PublicationIdentity]Record
}

// NewPublisher joins a local volume to the index responsible for availability.
func NewPublisher(bodies *LocalStore, index Index) (*Publisher, error) {
	if bodies == nil || index == nil {
		return nil, errors.New("artifact publisher requires body storage and an index")
	}
	return &Publisher{bodies: bodies, index: index, writeGate: make(chan struct{}, 1), unconfirmed: make(map[PublicationIdentity]Record)}, nil
}

// Publish stages already validated bytes, applies publication identity and
// returns only an index-confirmed record. Database failures retain any installed
// body for later ownership reconciliation.
func (p *Publisher) Publish(ctx context.Context, spec PublicationSpec, source io.Reader, limit int64) (Record, error) {
	if spec.ReportedRows != nil && (spec.Identity.OutputSlot != "dataset" || *spec.ReportedRows < 0) {
		return Record{}, ErrIntegrity
	}
	if !spec.Identity.valid() || !spec.Kind.Valid() ||
		(spec.UploadIntegrity != nil && (spec.Identity.UploadKey == "" || !spec.UploadIntegrity.valid())) {
		return Record{}, errors.New("invalid artifact publication specification")
	}
	staged, err := p.bodies.stage(ctx, source, limit, nil)
	if err != nil {
		return Record{}, err
	}
	defer p.bodies.root.Remove(staged.path)
	digest, err := publicationDigest(spec, staged.Integrity)
	if err != nil {
		return Record{}, err
	}
	select {
	case p.writeGate <- struct{}{}:
		defer func() { <-p.writeGate }()
	case <-ctx.Done():
		return Record{}, ctx.Err()
	}

	return p.publishStaged(ctx, spec, staged, digest)
}

func (p *Publisher) publishStaged(ctx context.Context, spec PublicationSpec, staged stagedBody, digest string) (Record, error) {
	record, err := p.index.Lookup(ctx, spec.Identity)
	if err == nil {
		return p.checkExisting(ctx, record, spec.Identity, digest)
	}
	if !errors.Is(err, ErrNotIndexed) {
		return Record{}, fmt.Errorf("lookup artifact publication: %w", err)
	}
	if candidate, retry := p.unconfirmed[spec.Identity]; retry {
		return p.resumePublication(ctx, candidate, digest)
	}
	body, err := p.bodies.install(ctx, staged)
	if err != nil {
		return Record{}, err
	}
	candidate := Record{ProjectID: spec.ProjectID, Identity: spec.Identity, Kind: spec.Kind, SourceRef: spec.SourceRef,
		RequestedFileID: spec.FileID, OriginalName: spec.OriginalName, RequestDigest: digest, Body: body, Available: true}
	if spec.ReportedRows != nil {
		rows := *spec.ReportedRows
		candidate.ReportedRows = &rows
	}
	return p.registerPublication(ctx, candidate)
}

// Resume verifies the existing body before attempting registration under the
// same unique publication identity. It never allocates another body.
func (p *Publisher) resumePublication(ctx context.Context, candidate Record, digest string) (Record, error) {
	if candidate.RequestDigest != digest {
		return Record{}, ErrPublicationConflict
	}
	reader, err := p.bodies.OpenVerified(ctx, candidate.Body)
	if err != nil {
		return Record{}, errors.Join(ErrIndexCommitUnknown, err)
	}
	if err := reader.Close(); err != nil {
		return Record{}, errors.Join(ErrIndexCommitUnknown, err)
	}
	return p.registerPublication(ctx, candidate)
}

func (p *Publisher) registerPublication(ctx context.Context, candidate Record) (Record, error) {
	record, err := p.index.Create(ctx, candidate)
	if errors.Is(err, ErrIndexCommitUnknown) || errors.Is(err, ErrPublicationConflict) {
		if errors.Is(err, ErrIndexCommitUnknown) {
			p.unconfirmed[candidate.Identity] = candidate
		}
		record, err = p.index.Lookup(ctx, candidate.Identity)
		if err != nil {
			return Record{}, fmt.Errorf("confirm artifact publication: %w: %w", ErrIndexCommitUnknown, err)
		}
		return p.checkExisting(ctx, record, candidate.Identity, candidate.RequestDigest)
	}
	if err != nil {
		return Record{}, fmt.Errorf("register published artifact: %w", err)
	}
	if record.Identity != candidate.Identity || record.RequestDigest != candidate.RequestDigest || record.Body != candidate.Body ||
		!record.Ref.Valid() {
		p.unconfirmed[candidate.Identity] = candidate
		return Record{}, ErrIndexCommitUnknown
	}
	delete(p.unconfirmed, candidate.Identity)
	if !record.Available {
		return p.checkExisting(ctx, record, candidate.Identity, candidate.RequestDigest)
	}
	return record, nil
}

func publicationDigest(spec PublicationSpec, bytes Integrity) (string, error) {
	if spec.UploadIntegrity != nil {
		bytes = *spec.UploadIntegrity
	}
	body, err := json.Marshal(struct {
		Kind         contract.Ref
		FileID       string
		Integrity    Integrity
		ProjectID    string       `json:",omitempty"`
		ReportedRows *int         `json:",omitempty"`
		SourceRef    contract.Ref `json:",omitzero"`
	}{spec.Kind, spec.FileID, bytes, spec.ProjectID, spec.ReportedRows, spec.SourceRef})
	if err != nil {
		return "", fmt.Errorf("encode publication identity: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyReportedRows binds the original manifest count to the indexed bytes.
func VerifyReportedRows(rec Record, rows int) bool {
	digest, err := publicationDigest(PublicationSpec{Kind: rec.Kind, ReportedRows: &rows}, rec.Body.Integrity)
	return err == nil && digest == rec.RequestDigest
}

func (p *Publisher) checkExisting(ctx context.Context, record Record, identity PublicationIdentity, digest string) (Record, error) {
	if !record.Ref.Valid() || record.Identity != identity {
		return Record{}, ErrIndexCommitUnknown
	}
	delete(p.unconfirmed, identity)
	if record.RequestDigest != digest {
		return Record{}, ErrPublicationConflict
	}
	if !record.Available {
		if identity.UploadKey != "" {
			return record, nil
		}
		if record.ExpiredForNewUse {
			return Record{}, ErrPastRetention
		}
		return Record{}, ErrBodyMissing
	}
	return p.verifyExistingBody(ctx, record)
}

func (p *Publisher) verifyExistingBody(ctx context.Context, record Record) (Record, error) {
	reader, err := p.bodies.OpenVerified(ctx, record.Body)
	if err != nil {
		// Only a direct upload may return an unavailable receipt. Runtime
		// outputs still require verified bytes before their producer can finish.
		index, ok := p.index.(LifecycleIndex)
		if !ok || record.Identity.UploadKey == "" {
			return Record{}, err
		}
		var state Availability
		switch {
		case errors.Is(err, ErrBodyMissing):
			state = Missing
		case errors.Is(err, ErrIntegrity):
			state = Corrupt
		default:
			return Record{}, err
		}
		if err := index.ChangeAvailability(ctx, record.Ref, Available, state); err != nil {
			return Record{}, fmt.Errorf("record upload body state: %w", err)
		}
		record.Available = false
		return record, nil
	}
	if err := reader.Close(); err != nil {
		return Record{}, fmt.Errorf("close verified publication: %w", err)
	}
	return record, nil
}
