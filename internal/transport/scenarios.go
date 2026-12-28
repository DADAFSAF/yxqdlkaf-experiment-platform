package transport

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// RegisterScenarios mounts the shared V3 scenario configuration routes.
// In read-only mode writes receive a stable error without reaching storage.
func RegisterScenarios(mux *http.ServeMux, repository interface {
	scenario.Store
	scenario.HistoryReader
}, readOnly bool, referenceMappers ...map[scenario.Ref]scenario.StepReferenceMapper) error {
	if mux == nil || repository == nil {
		return errors.New("scenario routes require a repository")
	}
	service := scenario.Service{Store: repository}
	if len(referenceMappers) > 0 {
		service.MapStepReferences = referenceMappers[0]
	}
	handler := scenarioRoutes{service: service, readOnly: readOnly}
	mux.HandleFunc("GET /api/v3/scenarios", scenarioHistory(repository))
	mux.HandleFunc("POST /api/v3/scenarios/import-steps", handler.importSteps)
	mux.HandleFunc("POST /api/v3/scenarios", handler.create)
	mux.HandleFunc("POST /api/v3/scenarios/{id}/versions", handler.revise)
	mux.HandleFunc("GET /api/v3/scenarios/{id}/versions/{version}", handler.get)
	mux.HandleFunc("GET /api/v3/scenarios/compare", handler.compare)
	return nil
}

type scenarioRoutes struct {
	service  scenario.Service
	readOnly bool
}

func (s scenarioRoutes) create(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeError(w, http.StatusServiceUnavailable, "read_only")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_scenario_query")
		return
	}
	var request scenario.Definition
	if !decodeJSONRequest(w, r, &configurationRequest{&request}, "invalid_scenario_json", "scenario_body_too_large") {
		return
	}
	if request.From != nil && (!validSelector(request.From.ID) || !validSelector(request.From.Version)) {
		writeError(w, 400, "invalid_scenario_json")
		return
	}
	version, err := s.service.Create(r.Context(), request, "api")
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, version)
}

func (s scenarioRoutes) revise(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeError(w, http.StatusServiceUnavailable, "read_only")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_scenario_query")
		return
	}
	var request struct {
		BaseVersion string `json:"base_version"`
		scenario.Definition
	}
	if !decodeJSONRequest(w, r, &configurationRequest{&request}, "invalid_scenario_json", "scenario_body_too_large") {
		return
	}
	id := r.PathValue("id")
	if !validSelector(id) {
		writeError(w, 400, "invalid_scenario_id")
		return
	}
	version, err := s.service.Revise(r.Context(), id, request.BaseVersion, request.Definition, "api")
	if errors.Is(err, scenario.ErrRevisionConflict) {
		current, err := s.service.Store.Head(r.Context(), id)
		if err != nil {
			writeScenarioError(w, err)
			return
		}
		writeJSON(w, http.StatusConflict, struct {
			Code    string `json:"code"`
			Current string `json:"current_version"`
		}{"scenario_base_conflict", current.Version})
		return
	}
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, version)
}

func (s scenarioRoutes) get(w http.ResponseWriter, r *http.Request) {
	ref := scenario.Ref{ID: r.PathValue("id"), Version: r.PathValue("version")}
	if !validSelector(ref.ID) || !validSelector(ref.Version) || r.URL.RawQuery != "" {
		writeError(w, 400, "exact_scenario_versions_required")
		return
	}
	version, err := s.service.Store.FindVersion(r.Context(), ref)
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, version)
}

func (s scenarioRoutes) compare(w http.ResponseWriter, r *http.Request) {
	query, ok := exactVersionQuery(r, "left_id", "left_version", "right_id", "right_version")
	if !ok {
		writeError(w, http.StatusBadRequest, "exact_scenario_versions_required")
		return
	}
	left := scenario.Ref{ID: query.Get("left_id"), Version: query.Get("left_version")}
	right := scenario.Ref{ID: query.Get("right_id"), Version: query.Get("right_version")}
	leftVersion, err := s.service.Store.FindVersion(r.Context(), left)
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	rightVersion, err := s.service.Store.FindVersion(r.Context(), right)
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Left  scenario.Version `json:"left"`
		Right scenario.Version `json:"right"`
	}{leftVersion, rightVersion})
}

func decodeJSONRequest(w http.ResponseWriter, r *http.Request, target any, invalid, tooLarge string) bool {
	const maximum = 1024 * 1024
	if r.ContentLength > maximum {
		writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
		return false
	}
	reader := http.MaxBytesReader(w, r.Body, maximum)
	defer reader.Close()
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(target)
	if err == nil {
		if tail := decoder.Decode(new(json.RawMessage)); !errors.Is(tail, io.EOF) {
			err = errors.Join(errors.New("unexpected second JSON value"), tail)
		}
	}
	if err == nil {
		return true
	}
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
	} else {
		writeError(w, http.StatusBadRequest, invalid)
	}
	return false
}

func writeScenarioError(w http.ResponseWriter, err error) {
	var field *scenario.FieldError
	switch {
	case errors.As(err, &field):
		writeJSON(w, http.StatusUnprocessableEntity, struct {
			Code   string `json:"code"`
			Field  string `json:"field"`
			Detail string `json:"detail"`
		}{"invalid_scenario", field.Field, field.Detail})
	case errors.Is(err, scenario.ErrProjectChange):
		writeError(w, http.StatusUnprocessableEntity, "copy_required_for_project_change")
	case errors.Is(err, scenario.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "scenario_base_conflict")
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "scenario_version_not_found")
	default:
		writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
	}
}

func (s scenarioRoutes) importSteps(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeError(w, http.StatusServiceUnavailable, "read_only")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, 400, "invalid_scenario_query")
		return
	}
	var req scenario.StepImport
	if !decodeJSONRequest(w, r, &fixedRequest{&req}, "invalid_scenario_json", "scenario_body_too_large") {
		return
	}
	if !validSelector(req.Source.ID) || !validSelector(req.Source.Version) {
		writeError(w, 400, "exact_scenario_versions_required")
		return
	}
	steps, err := s.service.ImportSteps(r.Context(), req)
	if err != nil {
		writeScenarioError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		Steps []scenario.Step `json:"steps"`
	}{steps})
}
