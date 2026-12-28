// Package transport exposes the V3 API over the loopback service listener.
package transport

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// RunReader supplies committed snapshots and event pages.
type RunReader interface {
	Timeline(context.Context, string, int64, int) (persistence.TimelinePage, error)
}

// RegisterRunQueries mounts the read-only run endpoints using a deployment
// generation that must live outside the restored business database.
func RegisterRunQueries(mux *http.ServeMux, reader RunReader, generation string) error {
	if mux == nil || reader == nil || generation == "" {
		return errors.New("run query registration requires a reader and recovery generation")
	}
	routes := runQueries{reader: reader, generation: generation}
	mux.HandleFunc("GET /api/v3/runs/{id}", routes.snapshot)
	mux.HandleFunc("GET /api/v3/runs/{id}/events", routes.events)
	return nil
}

type runQueries struct {
	reader     RunReader
	generation string
}

func (q runQueries) version(runID string) string {
	hash := sha256.Sum256([]byte("v3-stream\x00" + q.generation + "\x00" + runID))
	return hex.EncodeToString(hash[:])
}

func (q runQueries) snapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSelector(id) || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_run_id")
		return
	}
	page, err := q.reader.Timeline(r.Context(), id, 0, 1)
	if err != nil {
		writeReadError(w, err)
		return
	}
	snapshot := page.Snapshot
	writeJSON(w, http.StatusOK, struct {
		persistence.RunSnapshot
		EventStreamVersion string `json:"event_stream_version"`
	}{snapshot, q.version(id)})
}

func (q runQueries) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	query, ok := selectorQuery(r, "after_seq", "event_stream_version", "limit")
	if !ok || !validSelector(id) {
		writeError(w, http.StatusBadRequest, "invalid_event_cursor")
		return
	}
	version := q.version(id)
	after, err := strconv.ParseInt(query.Get("after_seq"), 10, 64)
	if err != nil || after < 0 || query.Get("event_stream_version") == "" {
		writeError(w, http.StatusBadRequest, "invalid_event_cursor")
		return
	}
	limit := 100
	if raw := query.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 500 {
			writeError(w, http.StatusBadRequest, "invalid_event_limit")
			return
		}
	}
	if query.Get("event_stream_version") != version {
		writeError(w, http.StatusConflict, "event_stream_changed")
		return
	}
	page, err := q.reader.Timeline(r.Context(), id, after, limit)
	if err != nil {
		writeReadError(w, err)
		return
	}
	if after > page.Snapshot.LastEventSeq {
		writeError(w, http.StatusConflict, "event_cursor_ahead")
		return
	}
	// The page and head come from one repeatable-read snapshot. A gap is
	// not a generation change: keep the caller's last verified cursor.
	if !continuousEvents(page, after, limit) {
		writeError(w, http.StatusServiceUnavailable, "event_page_incomplete")
		return
	}
	next := after
	events := make([]eventView, 0, len(page.Events))
	for _, event := range page.Events {
		next = event.Seq
		events = append(events, publicEvent(event))
	}
	writeJSON(w, http.StatusOK, struct {
		Version string      `json:"event_stream_version"`
		Events  []eventView `json:"events"`
		Next    int64       `json:"next_after_seq"`
		More    bool        `json:"has_more"`
	}{version, events, next, page.HasMore})
}

func continuousEvents(page persistence.TimelinePage, after int64, limit int) bool {
	if len(page.Events) > limit || (len(page.Events) == 0 && page.HasMore) {
		return false
	}
	last := after
	for _, e := range page.Events {
		if e.Seq <= last || e.Seq != last+1 {
			return false
		}
		last = e.Seq
	}
	head := page.Snapshot.LastEventSeq
	return last <= head && page.HasMore == (last < head)
}

type loadWindowView struct {
	Start     time.Time `json:"window_start"`
	End       time.Time `json:"window_end"`
	Covered   *bool     `json:"covered"`
	Starts    *int64    `json:"starts,omitempty"`
	Responses *int64    `json:"responses,omitempty"`
	Failed    *int64    `json:"failed,omitempty"`
	Dropped   *int64    `json:"dropped_iterations,omitempty"`
}

// Expose counts only. PostgreSQL timestamps have microsecond precision.
func publicLoadWindow(event persistence.RunEvent) *loadWindowView {
	var w loadWindowView
	if json.Unmarshal(event.Payload, &w) != nil || w.Covered == nil || w.Start.IsZero() || !w.End.After(w.Start) ||
		w.End.Sub(w.Start)%time.Millisecond != 0 || !w.End.Truncate(time.Microsecond).Equal(event.OccurredAt.Truncate(time.Microsecond)) ||
		event.StepKey == "" || event.AttemptID == "" {
		return nil
	}
	if !*w.Covered {
		return &loadWindowView{Start: w.Start, End: w.End, Covered: w.Covered}
	}
	for _, n := range []*int64{w.Starts, w.Responses, w.Failed, w.Dropped} {
		if n == nil || *n < 0 || *n > 1<<53-1 {
			return nil
		}
	}
	if *w.Failed > *w.Responses {
		return nil
	}
	return &w
}

type counterView struct {
	Source  string    `json:"source_id"`
	Version string    `json:"source_version"`
	Start   time.Time `json:"window_start"`
	End     time.Time `json:"window_end"`
	Count   int64     `json:"request_count"`
}

type eventView struct {
	Timing             contract.LaunchTiming   `json:"launch_timing,omitzero"`
	CleanupDeadline    time.Time               `json:"cleanup_deadline,omitzero"`
	Software           *contract.ToolRelease   `json:"software,omitempty"`
	Tool               contract.Ref            `json:"tool,omitzero"`
	Missing            *contract.CounterWindow `json:"missing_window,omitempty"`
	Independent        *counterView            `json:"independent,omitempty"`
	LoadWindow         *loadWindowView         `json:"load_window,omitempty"`
	LoadObservationSeq int64                   `json:"load_observation_seq,omitempty"`
	Prerequisites      []persistence.StepBasis `json:"prerequisites,omitempty"`
	BlockedBy          *persistence.StepBasis  `json:"blocked_by,omitempty"`
	ReceiptSeq         int64                   `json:"receipt_seq,omitempty"`
	Seq                int64                   `json:"seq"`
	StepKey            string                  `json:"step_key,omitempty"`
	AttemptID          string                  `json:"attempt_id,omitempty"`
	Kind               string                  `json:"kind"`
	OccurredAt         time.Time               `json:"occurred_at"`
	ObservedAt         time.Time               `json:"observed_at"`
	InternalRequestID  string                  `json:"internal_request_id,omitempty"`
	ResultID           string                  `json:"result_id,omitempty"`
	Action             string                  `json:"action,omitempty"`
	Delivery           string                  `json:"delivery,omitempty"`
	ErrorCode          string                  `json:"error_code,omitempty"`
	WaitFailure        string                  `json:"wait_failure,omitempty"`
	MiddlewareEvidence string                  `json:"middleware_evidence,omitempty"`
	RemoteStatus       string                  `json:"remote_status,omitempty"`
	RemoteExited       *bool                   `json:"remote_exited,omitempty"`
	RemoteReclaimed    *bool                   `json:"remote_reclaimed,omitempty"`
	CleanupPending     bool                    `json:"cleanup_pending,omitempty"`
}

// A local wait decision and the outcome of the control request are distinct.
// Expose only known task causes, never the request body or original handle.
func publicTaskWait(call contract.ExecutionCall) string {
	if call.Executor.ID == "task-http" && (call.Action == contract.ActionInspect || call.Action == contract.ActionStop) {
		switch call.WaitFailure {
		case "task_wait_timeout", "run_cancelled", "dependency_lost", "storage_outage", "recovery_interrupted":
			return call.WaitFailure
		}
	}
	return ""
}

func publicEvent(event persistence.RunEvent) eventView {
	view := eventView{Seq: event.Seq, StepKey: event.StepKey, AttemptID: event.AttemptID, Kind: event.Kind,
		OccurredAt: event.OccurredAt, ObservedAt: event.ObservedAt, InternalRequestID: event.InternalRequestID, ResultID: event.ResultID}
	switch event.Kind {
	case "collect_requested", "collect_dispatched":
		view.Action = "collect"
	case "collect_result":
		view.Action = "collect"
		view.ErrorCode = "observation_unavailable"
		var r contract.CollectReceipt
		if json.Unmarshal(event.Payload, &r) != nil || r.ID == "" || r.Request == "" || r.ID != event.ResultID || r.Request != event.InternalRequestID {
			break
		}
		if m := r.Missing; r.Gap != "" && m != nil && m.Source != "" && m.Version != "" && m.End.After(m.Start) {
			view.Missing = m
		}
		switch r.Gap {
		case "observation_interrupted":
			view.ErrorCode = r.Gap
		case "observation_identity_mismatch", "observation_timeout_or_cancelled":
			view.ErrorCode = r.Gap
		case "":
			o := r.Observation
			if r.Read && o != nil && o.Step == event.StepKey && o.Attempt == event.AttemptID && o.Source != "" && o.Version != "" && o.End.After(o.Start) && o.Count != nil && *o.Count >= 0 && *o.Count <= 1<<53-1 {
				view.Independent = &counterView{o.Source, o.Version, o.Start, o.End, *o.Count}
				view.ErrorCode = ""
			}
		}
	case "load_observation", "load_observation_late":
		view.LoadWindow = publicLoadWindow(event)
	case "step_schedulable", "step_finished", "step_ready":
		var body struct {
			Prerequisites      []persistence.StepBasis `json:"prerequisites"`
			BlockedBy          *persistence.StepBasis  `json:"blocked_by"`
			ReceiptSeq         int64                   `json:"receipt_seq"`
			LoadObservationSeq int64                   `json:"load_observation_seq"`
		}
		if json.Unmarshal(event.Payload, &body) == nil {
			switch event.Kind {
			case "step_schedulable":
				view.Prerequisites = body.Prerequisites
			case "step_finished":
				view.BlockedBy = body.BlockedBy
			case "step_ready":
				view.ReceiptSeq = body.ReceiptSeq
				if body.LoadObservationSeq > 0 && body.LoadObservationSeq < event.Seq {
					view.LoadObservationSeq = body.LoadObservationSeq
				}
			}
		}
	}
	if event.Kind == "execution_call_recorded" {
		var body struct {
			Call contract.ExecutionCall `json:"call"`
		}
		if json.Unmarshal(event.Payload, &body) == nil {
			view.Action = string(body.Call.Action)
			view.CleanupDeadline = body.Call.CleanupDeadline
			view.WaitFailure = publicTaskWait(body.Call)
			if body.Call.Tool.Valid() {
				view.Tool = body.Call.Tool
			}
		}
	}
	if event.Kind == "execution_receipt_recorded" {
		var body struct {
			Fact struct {
				Timing    contract.LaunchTiming  `json:"launch_timing"`
				Software  contract.ToolRelease   `json:"software"`
				Call      contract.ExecutionCall `json:"call"`
				Delivery  string                 `json:"delivery"`
				ErrorCode string                 `json:"error_code"`
				Snapshot  struct {
					MiddlewareEvidence string
					RemoteStatus       string
					CleanupPending     bool
					Exited             *bool
					Reclaimed          *bool
				} `json:"snapshot"`
			} `json:"fact"`
		}
		if json.Unmarshal(event.Payload, &body) == nil {
			view.CleanupDeadline = body.Fact.Call.CleanupDeadline
			if body.Fact.Call.Action == contract.ActionStart {
				view.Timing = body.Fact.Timing
			}
			if body.Fact.Call.Tool.Valid() {
				view.Tool = body.Fact.Call.Tool
				if body.Fact.Call.Action == contract.ActionStart {
					view.Software = &body.Fact.Software
				}
			}
			view.Delivery, view.ErrorCode = body.Fact.Delivery, body.Fact.ErrorCode
			view.WaitFailure = publicTaskWait(body.Fact.Call)
			view.RemoteStatus = body.Fact.Snapshot.RemoteStatus
			view.CleanupPending = body.Fact.Snapshot.CleanupPending
			if view.RemoteStatus != "" {
				switch evidence := body.Fact.Snapshot.MiddlewareEvidence; evidence {
				case "checks_passed", "checks_failed", "checks_missing", "binding_unconfirmed", "binding_changed", "awaiting_result":
					view.MiddlewareEvidence = evidence
				}
				view.RemoteExited = body.Fact.Snapshot.Exited
				view.RemoteReclaimed = body.Fact.Snapshot.Reclaimed
			}
		}
	}
	return view
}

func writeReadError(w http.ResponseWriter, err error) {
	writeReadErrorCode(w, err, "run_not_found")
}

func writeReadErrorCode(w http.ResponseWriter, err error, notFound string) {
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, notFound)
		return
	}
	writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, struct {
		Code string `json:"code"`
	}{code})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
