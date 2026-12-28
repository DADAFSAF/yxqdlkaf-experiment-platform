package transport

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dataset"
)

const projectFileLimit = 1 << 20

func (s sampleRoutes) validSuffix(name string) bool {
	return strings.HasSuffix(name, s.suffix) || s.kind.ID == "project-script" && (strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".sh"))
}

func parameterTemplate(ctx context.Context, src *os.File) ([]byte, error) {
	data, err := loadText(ctx, src)
	if err != nil {
		return nil, err
	}
	if !dataset.ValidRow(data) {
		return nil, artifact.ErrInvalidSample
	}
	return data, nil
}

// A stored project file is data only. It never becomes a tool registration.
func (s sampleRoutes) download(open OpenEvidenceBody) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, ok := sampleQuery(r)
		ref := contract.Ref{ID: r.PathValue("file_id"), Version: r.PathValue("version")}
		if !ok || len(q) != 1 || !sampleID.MatchString(ref.ID) {
			writeError(w, 400, "invalid_sample_query")
			return
		}
		item, err := s.index.Find(r.Context(), ref)
		switch {
		case errors.Is(err, artifact.ErrNotIndexed):
			writeError(w, 404, "sample_not_found")
			return
		case err != nil:
			writeError(w, 503, "sample_index_unavailable")
			return
		case item.ProjectID != q.Get("project_id") || item.Kind != s.kind || item.Identity.UploadKey == "":
			writeError(w, 404, "sample_not_found")
			return
		case item.Availability != "available" || item.ExpiredForNewUse:
			writeError(w, 409, "sample_unavailable")
			return
		case open == nil:
			writeError(w, 503, "sample_storage_unavailable")
			return
		}
		body, err := open(r.Context(), item)
		if errors.Is(err, artifact.ErrBodyMissing) || errors.Is(err, artifact.ErrIntegrity) || errors.Is(err, artifact.ErrUnavailable) || errors.Is(err, artifact.ErrPastRetention) {
			writeError(w, http.StatusConflict, "sample_unavailable")
			return
		}
		if err != nil {
			writeError(w, 503, "sample_storage_unavailable")
			return
		}
		defer body.Close()
		data, err := io.ReadAll(io.LimitReader(body, s.limit+1))
		if err != nil || int64(len(data)) != item.Body.SizeBytes || int64(len(data)) > s.limit {
			writeError(w, 503, "sample_storage_unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.OriginalName}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	}
}
