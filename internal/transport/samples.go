package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

const sampleLimit = 100_000_000

var sampleKey = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var sampleID = regexp.MustCompile("^[0-9a-f]{32}$")

func sampleView(indexed persistence.IndexedArtifact, writable bool) artifactEvidenceView {
	state := indexed.Availability
	if state == string(artifact.Available) && indexed.ExpiredForNewUse {
		state = "past_retention"
	}
	return artifactEvidenceView{
		Ref: indexed.Ref, Kind: indexed.Kind, Name: indexed.OriginalName, SizeBytes: indexed.Body.SizeBytes, SHA256: indexed.Body.SHA256, Availability: state, ExpiresAt: indexed.ExpiresAt,
		Retained: indexed.Retained, CanRetain: writable && !indexed.Retained && indexed.Availability == string(artifact.Available),
	}
}

type sampleRoutes struct {
	limit  int64
	kind   contract.Ref
	suffix string
	index  persistence.ArtifactIndex
	pub    *artifact.Publisher
	filter artifact.UploadFilter
	busy   chan struct{}
}

// RegisterSamples keeps raw sample conversion separate from Run execution.
func RegisterSamples(mux *http.ServeMux, index persistence.ArtifactIndex, pub *artifact.Publisher, filter artifact.UploadFilter, open OpenEvidenceBody) {
	busy := make(chan struct{}, 1)
	register := func(path, suffix string, kind contract.Ref, limit int64, validate artifact.UploadFilter) {
		s := sampleRoutes{kind: kind, limit: limit, suffix: suffix, index: index, pub: pub, filter: validate, busy: busy}
		mux.HandleFunc("GET /api/v3/"+path, s.list)
		mux.HandleFunc("POST /api/v3/"+path, s.upload)
		if path == "project-scripts" || path == "parameter-templates" {
			mux.HandleFunc("GET /api/v3/"+path+"/{file_id}/versions/{version}", s.download(open))
		}
	}
	register("samples", ".flow", contract.Ref{ID: "http-capture", Version: "v1"}, sampleLimit, filter)
	register("load-datasets", ".txt", contract.Ref{ID: "load-dataset", Version: "v1"}, sampleLimit, loadText)
	register("comparison-datasets", ".jsonl", capability.ComparisonInputRef, capability.ComparisonInputMaxBytes, comparisonJSONL)
	register("project-scripts", ".py", contract.Ref{ID: "project-script", Version: "v1"}, projectFileLimit, loadText)
	register("parameter-templates", ".json", contract.Ref{ID: "parameter-template", Version: "v1"}, projectFileLimit, parameterTemplate)
}

// k6 open() consumes text. Preserve the exact submitted bytes for binding.
// Dataset uploads grant no execution rights and cannot register a script.
func loadText(ctx context.Context, src *os.File) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(src, sampleLimit+1))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > sampleLimit || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return nil, artifact.ErrInvalidSample
	}
	return body, nil
}

func sampleQuery(r *http.Request) (url.Values, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	p := q.Get("project_id")
	return q, err == nil && len(q["project_id"]) == 1 && p != "" && strings.TrimSpace(p) == p && utf8.ValidString(p) && !strings.ContainsRune(p, 0)
}

func (s sampleRoutes) list(w http.ResponseWriter, r *http.Request) {
	q, ok := sampleQuery(r)
	offset, err := strconv.ParseUint(q.Get("offset"), 10, 31)
	if !ok || err != nil || len(q) != 2 || len(q["offset"]) != 1 {
		writeError(w, 400, "invalid_sample_query")
		return
	}
	items, err := s.index.ListSamples(r.Context(), q.Get("project_id"), s.kind, int(offset), 21)
	if err != nil {
		writeError(w, 503, "sample_index_unavailable")
		return
	}
	views := make([]artifactEvidenceView, 0, 20)
	for _, item := range items[:min(len(items), 20)] {
		views = append(views, sampleView(item, s.pub != nil))
	}
	writeJSON(w, 200, map[string]any{"upload_enabled": s.pub != nil && s.filter != nil, "items": views, "has_more": len(items) > 20})
}

func (s sampleRoutes) upload(w http.ResponseWriter, r *http.Request) {
	q, ok := sampleQuery(r)
	key, id := r.Header.Get("Idempotency-Key"), q.Get("file_id")
	if !ok || len(r.Header.Values("Idempotency-Key")) != 1 || !sampleKey.MatchString(key) || len(q) > 1 && !(len(q) == 2 && len(q["file_id"]) == 1 && sampleID.MatchString(id)) {
		writeError(w, 400, "invalid_sample_upload")
		return
	}
	if len(r.Header.Values("X-Sample-Name")) > 1 {
		writeError(w, 400, "invalid_sample_name")
		return
	}
	if len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/octet-stream" || len(r.Header.Values("Content-Encoding")) != 0 {
		if s.kind.ID != "http-capture" {
			writeError(w, 415, "raw_dataset_required")
			return
		}
		writeError(w, 415, "raw_flow_required")
		return
	}
	if r.ContentLength > s.limit {
		writeError(w, 413, "sample_too_large")
		return
	}
	if s.pub == nil || s.filter == nil {
		writeError(w, 503, "sample_import_unavailable")
		return
	}
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	default:
		writeError(w, 429, "sample_import_busy")
		return
	}
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = control.SetWriteDeadline(time.Now().Add(3 * time.Minute))
	name := "sample" + s.suffix
	if raw := r.Header.Get("X-Sample-Name"); raw != "" {
		decoded, err := url.PathUnescape(raw)
		if err != nil || len(decoded) > 240 || !utf8.ValidString(decoded) || strings.ContainsAny(decoded, "/\\:") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 || !s.validSuffix(strings.ToLower(decoded)) {
			writeError(w, 400, "invalid_sample_name")
			return
		}
		name = decoded
	}
	spec := artifact.PublicationSpec{ProjectID: q.Get("project_id"), Identity: artifact.PublicationIdentity{UploadKey: key}, Kind: s.kind, FileID: id, OriginalName: name}
	record, err := s.pub.Upload(r.Context(), spec, r.Body, s.limit, s.checkedFilter(spec))
	switch {
	case errors.Is(err, artifact.ErrTooLarge):
		writeError(w, 413, "sample_too_large")
	case errors.Is(err, artifact.ErrInvalidSample):
		if s.kind.ID != "http-capture" {
			writeError(w, 422, "invalid_dataset")
			return
		}
		writeError(w, 422, "invalid_flow")
	case errors.Is(err, artifact.ErrPublicationConflict):
		writeError(w, 409, "sample_conflict")
	case errors.Is(err, artifact.ErrNotIndexed):
		writeError(w, 404, "sample_not_found")
	case err != nil:
		writeError(w, 503, "sample_import_unavailable")
	default:
		item, err := s.index.Find(r.Context(), record.Ref)
		if err != nil {
			writeError(w, 503, "sample_index_unavailable")
			return
		}
		writeJSON(w, 201, sampleView(item, s.pub != nil))
	}
}

// Check the immutable owner after retry lookup and before installing any bytes.
// The index also checks the latest version inside the registration transaction.
func (s sampleRoutes) checkedFilter(spec artifact.PublicationSpec) artifact.UploadFilter {
	return func(ctx context.Context, raw *os.File) ([]byte, error) {
		if spec.FileID != "" {
			first, err := s.index.Find(ctx, contract.Ref{ID: spec.FileID, Version: "1"})
			if err != nil {
				return nil, err
			}
			if first.ProjectID != spec.ProjectID || first.Kind != spec.Kind || first.Identity.UploadKey == "" {
				return nil, artifact.ErrNotIndexed
			}
		}
		return s.filter(ctx, raw)
	}
}
