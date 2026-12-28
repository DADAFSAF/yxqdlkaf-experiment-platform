package transport

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

var baselineID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type BaselineStore interface {
	SaveBaseline(context.Context, persistence.BaselineRef) (persistence.Baseline, error)
	FindBaseline(context.Context, string) (persistence.Baseline, error)
	BaselineFor(context.Context, persistence.BaselineRef) (persistence.Baseline, error)
}

func baselineResponse(w http.ResponseWriter, b persistence.Baseline, err error) {
	if errors.Is(err, persistence.ErrBaselineUnavailable) {
		writeError(w, 409, "baseline_evidence_or_identity_mismatch")
		return
	}
	if err != nil {
		writeReadErrorCode(w, err, "baseline_or_report_not_found")
		return
	}
	writeJSON(w, 200, b)
}

// RegisterBaselines separates immutable writes from read-only measurement and lookup.
func RegisterBaselines(mux *http.ServeMux, store BaselineStore, readOnly bool) {
	mux.HandleFunc("POST /api/v3/baselines", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, 503, "read_only")
			return
		}
		var ref persistence.BaselineRef
		if r.URL.RawQuery != "" {
			writeError(w, 400, "invalid_baseline")
			return
		}
		if !decodeJSONRequest(w, r, &fixedRequest{&ref}, "invalid_baseline", "baseline_too_large") {
			return
		}
		if !validSelector(ref.Run) || !validSelector(ref.Report) || !validSelector(ref.Version) || !validSelector(ref.Evaluation) || !validSelector(ref.Rule) || !validSelector(ref.Metric) {
			writeError(w, 400, "invalid_baseline")
			return
		}
		b, err := store.SaveBaseline(r.Context(), ref)
		baselineResponse(w, b, err)
	})
	mux.HandleFunc("GET /api/v3/baselines/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !baselineID.MatchString(id) || r.URL.RawQuery != "" {
			writeError(w, 400, "invalid_baseline")
			return
		}
		b, err := store.FindBaseline(r.Context(), id)
		baselineResponse(w, b, err)
	})
	mux.HandleFunc("GET /api/v3/runs/{id}/measurement", func(w http.ResponseWriter, r *http.Request) {
		q, ok := selectorQuery(r, "version", "report_id", "evaluation_id", "rule_version", "metric", "window")
		ok = ok && q.Has("version") && q.Has("report_id") && q.Has("evaluation_id") && q.Has("rule_version") && q.Has("metric")
		if !ok || !validSelector(r.PathValue("id")) {
			writeError(w, 400, "invalid_measurement")
			return
		}
		b, err := store.BaselineFor(r.Context(), persistence.BaselineRef{Run: r.PathValue("id"), Report: q.Get("report_id"), Evaluation: q.Get("evaluation_id"), Version: q.Get("version"), Rule: q.Get("rule_version"), Metric: q.Get("metric"), Window: q.Get("window")})
		baselineResponse(w, b, err)
	})
}
