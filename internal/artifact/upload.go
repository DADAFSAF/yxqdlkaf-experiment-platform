package artifact

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
)

// UploadFilter converts a private, temporary input to publishable data.
type UploadFilter func(context.Context, *os.File) ([]byte, error)

// ErrInvalidSample indicates that the selected upload format rejected the input.
var ErrInvalidSample = errors.New("invalid sample for the selected format")

// Upload identifies retries by original bytes, even if filtering is lossy.
func (p *Publisher) Upload(ctx context.Context, spec PublicationSpec, src io.Reader, limit int64, filter UploadFilter) (Record, error) {
	if spec.Identity.UploadKey == "" || !spec.Identity.valid() || !spec.Kind.Valid() || filter == nil {
		return Record{}, errors.New("invalid upload")
	}
	raw, err := p.bodies.stage(ctx, src, limit, nil)
	if err != nil {
		return Record{}, err
	}
	defer p.bodies.root.Remove(raw.path)
	spec.UploadIntegrity = &raw.Integrity
	digest, err := publicationDigest(spec, raw.Integrity)
	if err != nil {
		return Record{}, err
	}
	if old, found, err := p.lookupUpload(ctx, spec.Identity, digest); err != nil || found {
		return old, err
	}
	return p.publishFilteredUpload(ctx, spec, raw, limit, filter)
}

func (p *Publisher) publishFilteredUpload(ctx context.Context, spec PublicationSpec, raw stagedBody, limit int64, filter UploadFilter) (Record, error) {
	file, err := p.bodies.root.Open(raw.path)
	if err != nil {
		return Record{}, err
	}
	defer file.Close()
	clean, err := filter(ctx, file)
	if err != nil {
		return Record{}, err
	}
	return p.Publish(ctx, spec, bytes.NewReader(clean), limit)
}

// Serialize verification with cleanup so a deletion in progress cannot be
// mistaken for a missing upload. Release the gate before running the filter.
func (p *Publisher) lookupUpload(ctx context.Context, id PublicationIdentity, digest string) (Record, bool, error) {
	select {
	case p.writeGate <- struct{}{}:
		defer func() { <-p.writeGate }()
	case <-ctx.Done():
		return Record{}, false, ctx.Err()
	}
	record, err := p.index.Lookup(ctx, id)
	if errors.Is(err, ErrNotIndexed) {
		if candidate, retry := p.unconfirmed[id]; retry {
			record, err := p.resumePublication(ctx, candidate, digest)
			return record, true, err
		}
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	record, err = p.checkExisting(ctx, record, id, digest)
	return record, true, err
}
