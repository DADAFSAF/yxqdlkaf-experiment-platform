// Package experiment manages the run lifecycle and its persisted evidence.
package experiment

import (
	"errors"
	"time"
)

// HTTP503 is the versioned identifier for the first fault scenario.
const HTTP503 = "http-fixed-503-v1"

// FixtureTarget is the only target admitted by this implementation.
const FixtureTarget = "local-http-fixture"

const (
	queued      = "queued"
	baseline    = "baseline"
	injected    = "injected"
	cleaning    = "cleaning"
	completed   = "completed"
	failed      = "failed"
	cancelled   = "cancelled"
	interrupted = "interrupted"
)

var (
	// ErrInvalid identifies an invalid scenario, target or timing parameter.
	ErrInvalid = errors.New("invalid experiment request")
	// ErrUnavailable identifies a fixture or service that cannot accept a run.
	ErrUnavailable = errors.New("experiment unavailable")
	// ErrBusy identifies an occupied execution slot.
	ErrBusy = errors.New("experiment slot occupied")
	// ErrNotFound identifies an unknown run.
	ErrNotFound = errors.New("experiment not found")
	// ErrRetry identifies a run that has not reached a clean terminal state.
	ErrRetry = errors.New("experiment is not ready to retry")
)

// Parameters is the immutable request recorded with each run.
type Parameters struct {
	TargetID            string `json:"target_id"`
	ScenarioID          string `json:"scenario_id"`
	InjectionDurationMS int    `json:"injection_duration_ms"`
	ClientTimeoutMS     int    `json:"client_timeout_ms"`
	RuleTTLMS           int    `json:"rule_ttl_ms"`
}

func (p Parameters) valid() bool {
	return p.TargetID == FixtureTarget && p.ScenarioID == HTTP503 &&
		p.InjectionDurationMS >= 100 && p.InjectionDurationMS <= 60_000 &&
		p.ClientTimeoutMS >= 50 && p.ClientTimeoutMS <= 2_000 &&
		p.RuleTTLMS >= p.InjectionDurationMS+p.ClientTimeoutMS && p.RuleTTLMS <= 65_000
}

// Evidence records an actual probe observation, or a reason when no status was received.
type Evidence struct {
	At             time.Time `json:"at"`
	ExpectedStatus int       `json:"expected_status"`
	ActualStatus   int       `json:"actual_status,omitempty"`
	Error          string    `json:"error,omitempty"`
}

func (e Evidence) passed() bool { return e.Error == "" && e.ActualStatus == e.ExpectedStatus }

// Run is a snapshot of one execution and its rule ownership and cleanup evidence.
type Run struct {
	ID            string     `json:"experiment_id"`
	RetryOf       string     `json:"retry_of,omitempty"`
	Parameters    Parameters `json:"parameters"`
	Status        string     `json:"status"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	StopRequested bool       `json:"stop_requested"`
	RuleIntent    bool       `json:"rule_intent"`
	Cleanup       string     `json:"cleanup"`
	CleanupError  string     `json:"cleanup_error,omitempty"`
	Error         string     `json:"error,omitempty"`
	Baseline      *Evidence  `json:"baseline,omitempty"`
	Injection     *Evidence  `json:"injection,omitempty"`
	Recovery      *Evidence  `json:"recovery,omitempty"`
}
