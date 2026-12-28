package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestEvidenceAvailabilityKeepsHistoricalReasonsDistinct(t *testing.T) {
	for _, tc := range []struct {
		state  artifact.Availability
		due    bool
		status int
		code   string
	}{
		{artifact.Available, false, 0, ""},
		{artifact.Available, true, http.StatusConflict, "artifact_past_retention"},
		{artifact.CleanupPending, true, http.StatusConflict, "artifact_cleanup_pending"},
		{artifact.Expired, true, http.StatusGone, "artifact_expired"},
		{artifact.Missing, false, http.StatusConflict, "artifact_body_missing"},
		{artifact.Corrupt, false, http.StatusConflict, "artifact_body_corrupt"},
		{artifact.Excluded, false, http.StatusConflict, "artifact_excluded_from_restore"},
	} {
		body := persistence.IndexedArtifact{Availability: string(tc.state), Record: artifact.Record{ExpiredForNewUse: tc.due}}
		code, status := bodyReadStatus(body)
		if code != tc.code || status != tc.status {
			t.Errorf("state %s due %t gave %s/%d; want %s/%d", tc.state, tc.due, code, status, tc.code, tc.status)
		}
	}
}

func TestUploadRejectsAmbiguousHeaders(t *testing.T) {
	mux := http.NewServeMux()
	RegisterSamples(mux, persistence.ArtifactIndex{}, nil, nil, nil)
	for _, tc := range []struct {
		name   string
		values []string
		status int
	}{
		{"X-Sample-Name", []string{"first.flow", "other.flow"}, 400},
		{"Content-Type", []string{"application/octet-stream", "application/json"}, 415},
		{"Content-Encoding", []string{"", "gzip"}, 415},
	} {
		req := httptest.NewRequest("POST", "/api/v3/samples?project_id=shop", nil)
		req.Header.Set("Idempotency-Key", "test")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header[tc.name] = tc.values
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s: got %d", tc.name, w.Code)
		}
	}
}

func TestEvidenceRejectsInvalidIdentity(t *testing.T) {
	mux := http.NewServeMux()
	// EXP-06 replays this exact test on the baseline before the writable
	// flag was added. Both versions must reject the same malformed IDs.
	var err error
	switch register := any(RegisterEvidenceQueries).(type) {
	case func(*http.ServeMux, RunEvidenceSource, OpenEvidenceBody, bool) error:
		err = register(mux, &reviewEvidence{}, nil, false)
	case func(*http.ServeMux, RunEvidenceSource, OpenEvidenceBody) error:
		err = register(mux, &reviewEvidence{}, nil)
	default:
		t.Fatalf("unsupported evidence registration signature %T", register)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"%00/evidence", "run/evidence/%ff", "run/evidence/%20e/content"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/"+path, nil))
		if w.Code != 400 {
			t.Errorf("%s: got %d", path, w.Code)
		}
	}
}

type deniedEvidenceIndex struct {
	artifact.Index
	artifact.LifecycleIndex
	state artifact.Availability
}

func (d deniedEvidenceIndex) FindLifecycle(context.Context, contract.Ref) (artifact.LifecycleRecord, error) {
	return artifact.LifecycleRecord{State: d.state}, nil
}

func TestEvidenceDownloadUsesStateObservedAtOpen(t *testing.T) {
	bodies, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer bodies.Close()
	ref := contract.Ref{ID: "sample", Version: "1"}
	for _, tc := range []struct {
		state artifact.Availability
		code  string
	}{
		{artifact.Excluded, "artifact_excluded_from_restore"},
		{artifact.CleanupPending, "artifact_cleanup_pending"},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			index := deniedEvidenceIndex{state: tc.state}
			publisher, err := artifact.NewPublisher(bodies, index)
			if err != nil {
				t.Fatal(err)
			}
			lifecycle, err := artifact.NewLifecycle(publisher, index)
			if err != nil {
				t.Fatal(err)
			}
			source := &reviewEvidence{file: persistence.IndexedArtifact{Availability: string(artifact.Available), Record: artifact.Record{Ref: ref}}}
			mux := http.NewServeMux()
			err = RegisterEvidenceQueries(mux, source, func(ctx context.Context, file persistence.IndexedArtifact) (io.ReadCloser, error) {
				return lifecycle.Open(ctx, file.Ref)
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/run/evidence/evidence/content?report_id=report&report_version=v1", nil))
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}
