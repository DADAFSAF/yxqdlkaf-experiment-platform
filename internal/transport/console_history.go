package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

func RegisterConsoleHistory(mux *http.ServeMux, store persistence.ConsoleHistory, readOnly bool) {
	mux.HandleFunc("GET /api/v3/runs", historyPage(false, func(ctx context.Context, q, _ string, offset int) ([]persistence.RunSummary, error) {
		return store.Runs(ctx, q, offset)
	}))
	mux.HandleFunc("GET /api/v3/retrospectives", historyPage(true, store.Reviews))
	mux.HandleFunc("DELETE /api/v3/retrospectives/{id}", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, 503, "read_only")
			return
		}
		if !validSelector(r.PathValue("id")) {
			writeError(w, http.StatusBadRequest, "invalid_retrospective_id")
			return
		}
		query, ok := exactVersionQuery(r, "version")
		if !ok {
			writeError(w, 400, "exact_retrospective_version_required")
			return
		}
		err := store.DeleteReview(r.Context(), r.PathValue("id"), query.Get("version"))
		switch {
		case errors.Is(err, retrospective.ErrConflict):
			writeError(w, 409, "retrospective_version_conflict")
		case err != nil:
			writeError(w, 503, "retrospective_delete_unconfirmed")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

func historyPage[T any](allowRunFilter bool, read func(context.Context, string, string, int) ([]T, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		values, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || !validHistoryFields(values, allowRunFilter) {
			writeError(w, http.StatusBadRequest, "invalid_history_query")
			return
		}
		q := strings.TrimSpace(values.Get("q"))
		offset := 0
		if values.Has("offset") {
			offset, err = strconv.Atoi(values.Get("offset"))
		}
		if len(q) > 512 || offset < 0 || err != nil {
			writeError(w, 400, "invalid_history_query")
			return
		}
		items, err := read(r.Context(), q, values.Get("run_id"), offset)
		if err != nil {
			writeReadError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, 200, struct {
			Items []T  `json:"items"`
			More  bool `json:"has_more"`
		}{items[:min(len(items), 20)], len(items) > 20})
	}
}

func validHistoryFields(values url.Values, allowRunFilter bool) bool {
	for name, v := range values {
		if len(v) != 1 || !utf8.ValidString(v[0]) || strings.ContainsRune(v[0], 0) {
			return false
		}
		switch name {
		case "q", "offset":
		case "run_id":
			if !allowRunFilter || v[0] == "" || strings.TrimSpace(v[0]) != v[0] {
				return false
			}
		default:
			return false
		}
	}
	return true
}
