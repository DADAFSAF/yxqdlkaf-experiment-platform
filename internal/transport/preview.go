package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Previewer is the shared write-side preview entry point.
type Previewer interface {
	Preview(context.Context, planner.PreviewRequest, int64, json.RawMessage) (planner.PreviewResult, error)
}

// RegisterPreview exposes discovery and plan creation. Preview needs an exact
// saved scenario version and writes a plan only after all checks pass.
func RegisterPreview(mux *http.ServeMux, directory *catalog.Catalog, preview Previewer, defaultBudget int64, readOnly bool) error {
	if mux == nil || (directory == nil && !readOnly) || !common.ValidBudgetMS(defaultBudget) {
		return errors.New("preview routes require a catalog and valid default budget")
	}
	routes := previewRoutes{catalog: directory, preview: preview, budget: defaultBudget, readOnly: readOnly}
	list, detail := routes.capabilities, routes.capability
	if directory == nil {
		list = func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "catalog_unavailable")
		}
		detail = list
	}
	mux.HandleFunc("GET /api/v3/capabilities", list)
	mux.HandleFunc("GET /api/v3/capabilities/{id}/versions/{version}", detail)
	mux.HandleFunc("POST /api/v3/plans", routes.plan)
	return nil
}

type previewRoutes struct {
	catalog  *catalog.Catalog
	preview  Previewer
	budget   int64
	readOnly bool
}

type disabledProvider struct {
	contract.Ref
	Reason string `json:"reason"`
}

// ModelTarget exposes public input names and limits, never the scoring key or credentials.
type ModelTarget struct {
	ScoreInput bool              `json:"score_input,omitempty"`
	Project    string            `json:"project_id"`
	Target     string            `json:"target"`
	Calls      int64             `json:"model_calls"`
	Context    string            `json:"context_field"`
	Fields     map[string]string `json:"input_fields"`
}

type capabilityView struct {
	ModelTargets      []ModelTarget      `json:"model_targets,omitempty"`
	Providers         []contract.Ref     `json:"providers"`
	DisabledProviders []disabledProvider `json:"disabled_providers,omitempty"`
	contract.Capability
	PreviewOnly       bool   `json:"preview_only,omitempty"`
	Unavailable       bool   `json:"unavailable,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

func (p previewRoutes) view(c contract.Capability) capabilityView {
	v := capabilityView{Capability: c}
	ref := contract.Ref{ID: c.Metadata.ID, Version: c.Metadata.Version}
	providers := p.catalog.ProvidersFor(ref)
	v.Providers = make([]contract.Ref, 0, len(providers))
	for _, provider := range providers {
		v.Providers = append(v.Providers, provider.Metadata)
		if reason := provider.Spec.StartupDisabledReason; reason != "" {
			v.DisabledProviders = append(v.DisabledProviders, disabledProvider{provider.Metadata, reason})
		}
	}
	if status, ok := p.preview.(interface{ UnavailableReason(contract.Ref) string }); ok {
		v.UnavailableReason = status.UnavailableReason(ref)
	}
	if len(providers) == 0 {
		v.UnavailableReason = "providers_missing"
	} else if len(v.DisabledProviders) == len(providers) {
		v.UnavailableReason = "providers_disabled"
	}
	v.PreviewOnly = strings.HasSuffix(v.UnavailableReason, "_preview_only")
	v.Unavailable = v.UnavailableReason != ""
	if source, ok := p.preview.(interface {
		ModelTargets(contract.Ref) []ModelTarget
	}); ok && !v.Unavailable {
		v.ModelTargets = source.ModelTargets(ref)
	}
	return v
}

// Never silently discard malformed filters or pick one of several conflicting values.
func validCapabilityFilters(query url.Values) bool {
	for key, values := range query {
		switch key {
		case "tag":
		case "q", "category", "offset", "limit":
			if len(values) != 1 {
				return false
			}
		default:
			return false
		}
		for _, v := range values {
			if !utf8.ValidString(v) || strings.ContainsRune(v, 0) || (key == "tag" && strings.TrimSpace(v) == "") {
				return false
			}
		}
	}
	return true
}

func (p previewRoutes) capabilities(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !validCapabilityFilters(query) {
		writeError(w, http.StatusBadRequest, "invalid_capability_query")
		return
	}
	offset, limit := 0, 50
	if value := query.Get("offset"); query.Has("offset") {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 {
			writeError(w, http.StatusBadRequest, "invalid_capability_offset")
			return
		}
	}
	if value := query.Get("limit"); query.Has("limit") {
		limit, err = strconv.Atoi(value)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest, "invalid_capability_limit")
			return
		}
	}
	found := p.catalog.Search(catalog.Query{Category: query.Get("category"), Text: query.Get("q"), Tags: query["tag"]})
	start := min(offset, len(found))
	last := start + min(limit, len(found)-start)
	items := make([]capabilityView, 0, last-start)
	for _, v := range found[start:last] {
		items = append(items, p.view(v))
	}
	writeJSON(w, http.StatusOK, struct {
		Items          []capabilityView `json:"items"`
		NextOffset     int              `json:"next_offset"`
		HasMore        bool             `json:"has_more"`
		PreviewEnabled bool             `json:"preview_enabled"`
	}{items, last, last < len(found), p.preview != nil && !p.readOnly})
}

func (p previewRoutes) capability(w http.ResponseWriter, r *http.Request) {
	ref := contract.Ref{ID: r.PathValue("id"), Version: r.PathValue("version")}
	if !ref.Valid() || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_capability_query")
		return
	}
	value, ok := p.catalog.Capability(ref)
	if !ok {
		writeError(w, http.StatusNotFound, "capability_version_not_found")
		return
	}
	writeJSON(w, http.StatusOK, p.view(value))
}

type displayedBinding struct {
	Origin       *scenario.Origin           `json:"origin,omitempty"`
	Inputs       map[string]scenario.Source `json:"inputs,omitempty"`
	Dependencies []scenario.Dependency      `json:"dependencies,omitempty"`
	StopAfter    *scenario.Dependency       `json:"stop_after,omitempty"`
	StepID       string                     `json:"step_key"`
	Provider     contract.Ref               `json:"provider"`
	Basis        planner.SelectionBasis     `json:"basis"`
}

func (p previewRoutes) plan(w http.ResponseWriter, r *http.Request) {
	if p.readOnly {
		writeError(w, http.StatusServiceUnavailable, "read_only")
		return
	}
	if p.preview == nil {
		writeError(w, http.StatusServiceUnavailable, "preview_bindings_unconfigured")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_plan_query")
		return
	}
	var request planner.PreviewRequest
	var retryOf, sourcePlan string
	fields := exactRequestFields{
		"scenario_id": &request.Scenario.ID, "scenario_version": &request.Scenario.Version,
		"target_overrides": &request.Targets, "parameter_overrides": &request.Overrides,
		"model_budget": &request.ModelBudget, "budget_ms": &request.BudgetMS,
		"retry_of": &retryOf, "source_plan_id": &sourcePlan,
	}
	count := len(fields)
	if !decodeJSONRequest(w, r, &configurationRequest{&fields}, "invalid_plan_json", "plan_body_too_large") {
		return
	}
	if retryOf != "" || sourcePlan != "" {
		if retryOf == "" || sourcePlan == "" || count-len(fields) != 2 {
			writeError(w, 400, "invalid_retry_source")
			return
		}
		service, ok := p.preview.(interface {
			RefreshRetry(context.Context, string, string) (planner.Snapshot, error)
		})
		if !ok {
			writeError(w, 503, "retry_preview_unavailable")
			return
		}
		plan, err := service.RefreshRetry(r.Context(), retryOf, sourcePlan)
		switch {
		case errors.Is(err, planner.ErrPlanUnavailable):
			writePreviewError(w, err)
		case errors.Is(err, persistence.ErrRetrySourceNotFound):
			writeError(w, http.StatusNotFound, "retry_source_not_found")
		case errors.Is(err, persistence.ErrRetryBlocked):
			writeError(w, 409, "retry_not_released")
		case errors.Is(err, persistence.ErrRetryMismatch):
			writeRetryMismatch(w, err)
		case errors.Is(err, runtime.ErrUnsupportedPlan):
			writeUnsupportedPlan(w, err)
		case errors.Is(err, planner.ErrGenerationChanged):
			writePreviewError(w, err)
		case err != nil:
			writeReadErrorCode(w, err, "retry_source_not_found")
		default:
			w.Header().Set("Location", "/api/v3/plans/"+plan.ID)
			writePlanView(w, http.StatusCreated, plan)
		}
		return
	}
	if !request.Scenario.Valid() {
		writeError(w, http.StatusBadRequest, "exact_scenario_version_required")
		return
	}
	budget := p.budget
	if request.BudgetMS != nil {
		budget = *request.BudgetMS
	}
	if !common.ValidBudgetMS(budget) {
		writeError(w, http.StatusBadRequest, "invalid_plan_budget")
		return
	}
	result, err := p.preview.Preview(r.Context(), request, budget, nil)
	if err != nil {
		writePreviewError(w, err)
		return
	}
	bindings := make([]displayedBinding, 0, len(result.Bindings))
	for _, item := range result.Bindings {
		bindings = append(bindings, displayedBinding{StepID: item.StepID, Provider: item.Binding.Provider.Metadata, Basis: item.Binding.Basis, Origin: item.Origin, Inputs: item.Inputs, Dependencies: item.Dependencies, StopAfter: item.StopAfter})
	}
	w.Header().Set("Location", "/api/v3/plans/"+result.ID)
	writeJSON(w, http.StatusCreated, struct {
		planner.PlanRef
		Eligibility  planner.Eligibility                              `json:"eligibility,omitempty"`
		Reset        *planner.ResetView                               `json:"reset,omitempty"`
		BudgetMS     int64                                            `json:"budget_ms"`
		BudgetSource planner.ParameterSource                          `json:"budget_source"`
		ModelBudget  *planner.ModelBudget                             `json:"model_budget,omitempty"`
		Bindings     []displayedBinding                               `json:"bindings"`
		Parameters   map[string]map[string]planner.EffectiveParameter `json:"parameters"`
		Limits       map[string]map[string]int64                      `json:"limits,omitempty"`
	}{result.PlanRef, result.Eligibility, result.Reset, result.BudgetMS, result.BudgetSource, result.ModelBudget, bindings, result.Parameters, result.Limits})
}

func writePreviewError(w http.ResponseWriter, err error) {
	var diagnostic *planner.RelationshipError
	switch {
	case errors.Is(err, planner.ErrPlanUnavailable):
		writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
	case errors.As(err, &diagnostic):
		writeJSON(w, http.StatusUnprocessableEntity, struct {
			Code   string `json:"code"`
			Step   string `json:"step_key"`
			Field  string `json:"field"`
			Detail string `json:"detail"`
		}{"invalid_plan", diagnostic.Step, diagnostic.Field, diagnostic.Detail})
	case errors.Is(err, planner.ErrGenerationChanged):
		writeError(w, http.StatusConflict, "submission_generation_changed")
	default:
		writeReadErrorCode(w, err, "scenario_version_not_found")
	}
}
