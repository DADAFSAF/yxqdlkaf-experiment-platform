// Package httpapi exposes the local fault experiment API.
package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/experiment"
)

// Handler mounts the initial fault API. All experiment routes require the local operator token.
func Handler(service *experiment.Service, token string) http.Handler {
	api := &server{service: service, tokenHash: sha256.Sum256([]byte(token))}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Status string `json:"status"`
		}{Status: "ok"})
	})
	// 部署后的只读就绪检查使用此入口。
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		probe := service.Readiness(r.Context())
		status := http.StatusOK
		state := "ready"
		// HTTP 503 是本平台主动注入的合法实验状态，不等于平台自身失去就绪。
		if probe.Error != "" || (probe.ActualStatus != http.StatusOK && probe.ActualStatus != http.StatusServiceUnavailable) {
			status, state = http.StatusServiceUnavailable, "not_ready"
		}
		writeJSON(w, status, struct {
			Status string `json:"status"`
		}{state})
	})
	mux.HandleFunc("GET /api/v1/fault/target", api.authorize(api.target))
	mux.HandleFunc("POST /api/v1/fault/runs", api.authorize(api.start))
	mux.HandleFunc("GET /api/v1/fault/runs/{id}", api.authorize(api.get))
	mux.HandleFunc("POST /api/v1/fault/runs/{id}/stop", api.authorize(api.stop))
	mux.HandleFunc("POST /api/v1/fault/runs/{id}/retry", api.authorize(api.retry))
	return mux
}

type server struct {
	service   *experiment.Service
	tokenHash [sha256.Size]byte
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (s *server) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		hash := sha256.Sum256([]byte(token))
		if !ok || token == "" || subtle.ConstantTimeCompare(hash[:], s.tokenHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSON(w, http.StatusUnauthorized, apiError{"unauthorized", "an operator token is required"})
			return
		}
		next(w, r)
	}
}

func (s *server) target(w http.ResponseWriter, r *http.Request) {
	evidence := s.service.Readiness(r.Context())
	status := "ready"
	if evidence.ActualStatus == http.StatusServiceUnavailable {
		status = "in_use"
	} else if evidence.Error != "" || evidence.ActualStatus != http.StatusOK {
		status = "unavailable"
	}
	writeJSON(w, http.StatusOK, struct {
		TargetID   string              `json:"target_id"`
		ScenarioID string              `json:"scenario_id"`
		Status     string              `json:"status"`
		CheckedAt  time.Time           `json:"checked_at"`
		Probe      experiment.Evidence `json:"probe"`
	}{experiment.FixtureTarget, experiment.HTTP503, status, evidence.At, evidence})
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, apiError{"content_type", "application/json is required"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var parameters experiment.Parameters
	if err := decoder.Decode(&parameters); err != nil {
		writeError(w, experiment.ErrInvalid)
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		writeError(w, experiment.ErrInvalid)
		return
	}
	run, err := s.service.Start(r.Context(), parameters)
	writeRun(w, http.StatusAccepted, run, err)
}

func (s *server) get(w http.ResponseWriter, r *http.Request) {
	run, err := s.service.Get(r.PathValue("id"))
	writeRun(w, http.StatusOK, run, err)
}

func (s *server) stop(w http.ResponseWriter, r *http.Request) {
	run, err := s.service.Stop(r.PathValue("id"))
	writeRun(w, http.StatusOK, run, err)
}

func (s *server) retry(w http.ResponseWriter, r *http.Request) {
	run, err := s.service.Retry(r.Context(), r.PathValue("id"))
	writeRun(w, http.StatusAccepted, run, err)
}

func writeRun(w http.ResponseWriter, status int, run experiment.Run, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	if status == http.StatusAccepted {
		w.Header().Set("Location", "/api/v1/fault/runs/"+run.ID)
	}
	writeJSON(w, status, run)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, experiment.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, apiError{"invalid_request", "invalid target, scenario, JSON or timing parameters"})
	case errors.Is(err, experiment.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{"not_found", "experiment not found"})
	case errors.Is(err, experiment.ErrBusy):
		writeJSON(w, http.StatusConflict, apiError{"slot_occupied", "the previous experiment still owns the execution slot"})
	case errors.Is(err, experiment.ErrRetry):
		writeJSON(w, http.StatusConflict, apiError{"retry_blocked", "the original run has not reached a clean terminal state"})
	case errors.Is(err, experiment.ErrUnavailable):
		writeJSON(w, http.StatusServiceUnavailable, apiError{"unavailable", "the local fixture or experiment service is unavailable"})
	default:
		slog.Error("fault API request failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal_error", "could not process the experiment request"})
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Debug("could not write fault API response", "error", err)
	}
}
