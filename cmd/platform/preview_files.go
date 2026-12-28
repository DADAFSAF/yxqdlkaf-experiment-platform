package main

import (
	"context"
	"errors"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
	"io"
	"strings"
)

type previewFiles struct {
	persistence.ArtifactIndex
	open transport.OpenEvidenceBody
}

func (f previewFiles) ProjectFile(ctx context.Context, project string, ref, kind contract.Ref, suffix string) ([]byte, error) {
	item, err := f.Find(ctx, ref)
	if errors.Is(err, artifact.ErrNotIndexed) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f.open == nil || project == "" || item.ProjectID != project || item.Identity.UploadKey == "" || item.Kind != kind || item.Availability != string(artifact.Available) || item.ExpiredForNewUse || item.Body.SizeBytes < 1 || item.Body.SizeBytes > 1<<20 {
		return nil, nil
	}
	if !strings.HasSuffix(strings.ToLower(item.OriginalName), suffix) {
		return nil, nil
	}
	reader, err := f.open(ctx, item)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err = errors.Join(err, reader.Close()); err != nil {
		return nil, err
	}
	if int64(len(data)) != item.Body.SizeBytes {
		return nil, artifact.ErrIntegrity
	}
	return data, nil
}
