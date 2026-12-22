package transport

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func scenarioHistory(reader scenario.HistoryReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		filter, ok := historyFilter(r.URL.RawQuery)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_scenario_query")
			return
		}
		page, err := reader.History(r.Context(), filter)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusConflict, "scenario_cursor_unavailable")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "scenario_history_unavailable")
			return
		}
		writeJSON(w, http.StatusOK, page)
	}
}

func historyFilter(raw string) (scenario.HistoryFilter, bool) {
	var q scenario.HistoryFilter
	fields, err := url.ParseQuery(raw)
	if err != nil {
		return q, false
	}
	for name, values := range fields {
		switch name {
		case "project_id", "q", "limit", "before_id", "before_version":
		default:
			return q, false
		}
		if len(values) != 1 || !utf8.ValidString(values[0]) || strings.ContainsRune(values[0], 0) {
			return q, false
		}
	}
	q.ProjectID = fields.Get("project_id")
	q.Text = strings.TrimSpace(fields.Get("q"))
	q.Limit = 20
	if fields.Has("limit") {
		q.Limit, err = strconv.Atoi(fields.Get("limit"))
		if err != nil || q.Limit < 1 || q.Limit > 100 {
			return q, false
		}
	}
	if fields.Has("before_id") || fields.Has("before_version") {
		q.Before = &scenario.Ref{ID: fields.Get("before_id"), Version: fields.Get("before_version")}
		if !validSelector(q.Before.ID) || !validSelector(q.Before.Version) {
			return q, false
		}
	}
	return q, true
}
