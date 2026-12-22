package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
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
	if err := RegisterEvidenceQueries(mux, &reviewEvidence{}, nil); err != nil {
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
