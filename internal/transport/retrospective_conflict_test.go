package transport

import (
	"context"
	"encoding/json"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type conflictingReviewStore struct{ ReviewStore }

func (conflictingReviewStore) Save(context.Context, retrospective.Draft) (retrospective.Revision, error) {
	return retrospective.Revision{}, &retrospective.VersionConflict{Current: "v4"}
}

func TestReviewConflictReturnsActualHead(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRetrospectives(mux, conflictingReviewStore{}, nil, nil, false)
	req := httptest.NewRequest(http.MethodPost, "/api/v3/retrospectives", strings.NewReader(`{"retrospective_id":"review","base_version":"v1"}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || rr.Code != 409 || body["code"] != "retrospective_version_conflict" || body["current_version"] != "v4" {
		t.Fatalf("unexpected conflict: %d %s", rr.Code, rr.Body.String())
	}
}
