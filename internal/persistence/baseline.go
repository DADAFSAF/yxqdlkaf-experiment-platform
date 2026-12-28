package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

var ErrBaselineUnavailable = errors.New("baseline identity or evidence unavailable")

type BaselineRef struct {
	Window     string `json:"window,omitempty"`
	Run        string `json:"run_id"`
	Report     string `json:"report_id"`
	Version    string `json:"version"`
	Evaluation string `json:"evaluation_id"`
	Rule       string `json:"rule_version"`
	Metric     string `json:"metric"`
}

type Baseline struct {
	BaselineRef
	ID          string    `json:"baseline_id"`
	Scope       string    `json:"execution_digest"`
	Phase       string    `json:"phase"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Numerator   int64     `json:"numerator"`
	Denominator int64     `json:"denominator"`
	Unit        string    `json:"unit"`
}

func (b *Baseline) measure(r evaluation.Result) error {
	if r.RunStatus != "completed" || !b.End.After(b.Start) || b.Start.IsZero() {
		return ErrBaselineUnavailable
	}
	if b.Metric == "load_error_rate_v1" {
		counts, start, span, ok := r.Intervention.RateSpan(b.Window)
		if !ok || start.Before(b.Start) || start.Add(span).Truncate(time.Microsecond).After(b.End) {
			return ErrBaselineUnavailable
		}
		b.Start, b.End, b.Phase = start, start.Add(span), b.Window
		b.Numerator, b.Denominator, b.Unit = counts.Failed, counts.Responses, "percent"
		return nil
	}
	if b.Window != "" {
		return ErrBaselineUnavailable
	}
	b.Phase = "whole_run"
	switch b.Metric {
	case "replay_match_v1":
		x := r.Replay
		if len(r.Evidence) == 0 {
			return ErrBaselineUnavailable
		}
		for _, v := range r.Evidence {
			if v.Status != "verified" {
				return ErrBaselineUnavailable
			}
		}
		if x == nil || x.MissingSteps != 0 || x.Unknown != 0 || x.NotSent != 0 || x.Matched < 0 || x.Mismatched < 0 || x.Matched > 1<<52-1 || x.Mismatched > 1<<52-1 {
			return ErrBaselineUnavailable
		}
		b.Numerator = int64(x.Matched)
		b.Denominator = b.Numerator + int64(x.Mismatched)
		if b.Denominator == 0 {
			return ErrBaselineUnavailable
		}
		b.Unit = "percent"
	case "model_calls_v1":
		x := r.ModelUsage
		if x == nil || x.MeasuredTasks <= 0 || x.UnmeasuredTasks != 0 || x.Skipped != 0 || x.Held != 0 || x.Confirmed < 0 || x.Confirmed > 1<<53-1 {
			return ErrBaselineUnavailable
		}
		b.Numerator, b.Denominator, b.Unit = x.Confirmed, 1, "calls"
	default:
		return ErrBaselineUnavailable
	}
	return nil
}

// Require explicit counters so a missing value cannot appear as a measured zero.
func completeCounters(raw json.RawMessage, metric string) bool {
	if metric == "load_error_rate_v1" {
		type counters struct {
			Failed *int64 `json:"failed"`
		}
		var report struct {
			Intervention struct {
				Windows struct {
					Rates struct{ Before, Recovery counters } `json:"rates"`
				} `json:"window_check"`
			} `json:"load_intervention"`
		}
		if json.Unmarshal(raw, &report) != nil {
			return false
		}
		pair := report.Intervention.Windows.Rates
		return pair.Before.Failed != nil && pair.Recovery.Failed != nil
	}
	section, keys := "replay", []string{"matched", "mismatched", "unknown", "not_sent"}
	if metric == "model_calls_v1" {
		section, keys = "model_usage", []string{"confirmed_calls", "held_calls", "measured_tasks", "unmeasured_tasks", "skipped_for_budget"}
	}
	var fields map[string]json.RawMessage
	var counters map[string]*int64
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields[section], &counters) != nil {
		return false
	}
	for _, k := range keys {
		if counters[k] == nil {
			return false
		}
	}
	return true
}

// BaselineFor derives immutable statistics from the selected publication only.
func (e Evaluations) BaselineFor(ctx context.Context, ref BaselineRef) (Baseline, error) {
	report, err := e.FindReport(ctx, ref.Run, ref.Version)
	if err != nil {
		return Baseline{}, err
	}
	if report.State != "completed" || ref.Version == "" || report.Version != ref.Version || report.ID != ref.Report || report.EvaluationID != ref.Evaluation || report.Rule != ref.Rule {
		return Baseline{}, ErrBaselineUnavailable
	}
	body, err := decodeReport(report.Body)
	if err != nil {
		return Baseline{}, err
	}
	if !completeCounters(report.Body, ref.Metric) {
		return Baseline{}, ErrBaselineUnavailable
	}
	b := Baseline{BaselineRef: ref}
	err = e.DB.QueryRowContext(ctx, `SELECT p.digest,r.started_at,r.finished_at FROM runs r JOIN plans p USING(plan_id)
 WHERE r.run_id=$1 AND r.status='completed' AND r.started_at IS NOT NULL AND r.finished_at IS NOT NULL`, ref.Run).Scan(&b.Scope, &b.Start, &b.End)
	if errors.Is(err, sql.ErrNoRows) {
		return Baseline{}, ErrBaselineUnavailable
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("read baseline span: %w", err)
	}
	b.Start, b.End = b.Start.UTC(), b.End.UTC()
	if err = b.measure(body); err != nil {
		return Baseline{}, err
	}
	key, err := json.Marshal(ref)
	if err != nil {
		return Baseline{}, err
	}
	b.ID = fmt.Sprintf("%x", sha256.Sum256(key))
	return b, nil
}

// SaveBaseline retries the same immutable selection without replacing prior versions.
func (e Evaluations) SaveBaseline(ctx context.Context, ref BaselineRef) (Baseline, error) {
	b, err := e.BaselineFor(ctx, ref)
	if err != nil {
		return Baseline{}, err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return Baseline{}, err
	}
	_, err = e.DB.ExecContext(ctx, `INSERT INTO baselines(baseline_id,run_id,report_id,report_version,evaluation_id,compare_contract,created_at)
 VALUES($1,$2,$3,$4,$5,$6::jsonb,now()) ON CONFLICT(baseline_id) DO NOTHING`, b.ID, b.Run, b.Report, b.Version, b.Evaluation, string(data))
	if err != nil {
		return Baseline{}, fmt.Errorf("save baseline: %w", err)
	}
	return e.FindBaseline(ctx, b.ID)
}

func (e Evaluations) FindBaseline(ctx context.Context, id string) (Baseline, error) {
	var ref BaselineRef
	var raw []byte
	err := e.DB.QueryRowContext(ctx, `SELECT run_id,report_id,report_version,evaluation_id,compare_contract FROM baselines WHERE baseline_id=$1`, id).Scan(&ref.Run, &ref.Report, &ref.Version, &ref.Evaluation, &raw)
	if err != nil {
		return Baseline{}, fmt.Errorf("find baseline: %w", err)
	}
	// A missing or null numerator must not decode as an observed zero.
	saved := Baseline{Numerator: -1}
	if err = json.Unmarshal(raw, &saved); err != nil || saved.Numerator < 0 {
		return Baseline{}, errPublication
	}
	ref.Rule, ref.Metric, ref.Window = saved.Rule, saved.Metric, saved.Window
	b, err := e.BaselineFor(ctx, ref)
	if err != nil {
		return Baseline{}, err
	}
	// Both rate units store the same integer counts. Only their display
	// scale differs. Never convert calls or relax the counter comparison.
	if b.Unit == "percent" && saved.Unit == "ratio" {
		b.Unit = saved.Unit
	}
	if b.ID != id || b != saved {
		return Baseline{}, errPublication
	}
	return b, nil
}
