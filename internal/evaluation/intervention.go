package evaluation

import "time"

// WindowCheck identifies the original load observations verified at Run close.
// Other event types may be interleaved between these sequence numbers.
type WindowCheck struct {
	Rates    *LoadRates `json:"rates,omitempty"`
	Status   string     `json:"status"`
	Count    int64      `json:"count,omitempty"`
	FirstSeq int64      `json:"first_seq,omitempty"`
	LastSeq  int64      `json:"last_seq,omitempty"`
}

// LoadIntervention contains only observed boundaries. An accepted rule and
// stable traffic say nothing about whether the caller traversed the proxy.
type LoadIntervention struct {
	Windows             *WindowCheck `json:"window_check,omitempty"`
	LoadStep            string       `json:"load_step"`
	FaultStep           string       `json:"fault_step"`
	FailureCode         string       `json:"failure_code,omitempty"`
	StableStart         time.Time    `json:"stable_start,omitzero"`
	StableEnd           time.Time    `json:"stable_end,omitzero"`
	RuleAcceptedAt      time.Time    `json:"rule_accepted_at,omitzero"`
	RuleMatchedAt       time.Time    `json:"rule_matched_at,omitzero"`
	RemovalConfirmedAt  time.Time    `json:"removal_confirmed_at,omitzero"`
	LoadStopConfirmedAt time.Time    `json:"load_stop_confirmed_at,omitzero"`
	RecoveryStart       time.Time    `json:"recovery_start,omitzero"`
	RecoveryEnd         time.Time    `json:"recovery_end,omitzero"`
	RequiredRecoveryMS  int64        `json:"required_recovery_ms"`
	RuleLoadOverlapMS   *int64       `json:"rule_load_overlap_ms,omitempty"`
}

// overlap intersects half-open spans, preserving the distinction between
// measured zero and unavailable evidence. Never extend a rule to cleanup time.
func (p *LoadIntervention) overlap() *int64 {
	if !p.verifiedWindows() || p.StableStart.IsZero() || !p.StableEnd.After(p.StableStart) ||
		p.RuleAcceptedAt.IsZero() || !p.RuleMatchedAt.After(p.RuleAcceptedAt) ||
		p.RemovalConfirmedAt.Before(p.RuleMatchedAt) {
		return nil
	}
	start, end := p.RuleAcceptedAt, p.RuleMatchedAt
	if start.Before(p.StableStart) {
		start = p.StableStart
	}
	if end.After(p.StableEnd) {
		end = p.StableEnd
	}
	ms := max(int64(0), end.Sub(start).Milliseconds())
	return &ms
}

func (p *LoadIntervention) verifiedWindows() bool {
	w := p.Windows
	return w != nil && w.Status == "verified" && w.Count > 0 && w.FirstSeq > 0 && w.LastSeq >= w.FirstSeq && w.Count <= w.LastSeq-w.FirstSeq+1
}

func (p *LoadIntervention) hasRecoveryLoad() bool {
	return p.verifiedWindows() && p.FailureCode == "" && p.RequiredRecoveryMS > 0 && !p.RemovalConfirmedAt.IsZero() &&
		!p.RecoveryStart.Before(p.RemovalConfirmedAt) && !p.RecoveryStart.Before(p.StableStart) && !p.StableStart.IsZero() &&
		!p.RecoveryEnd.After(p.StableEnd) && !p.StableEnd.After(p.LoadStopConfirmedAt) &&
		!p.RemovalConfirmedAt.Before(p.RuleMatchedAt) && p.RecoveryEnd.After(p.RecoveryStart) &&
		p.RequiredRecoveryMS <= int64((1<<63-1)/time.Millisecond) &&
		p.RecoveryEnd.Sub(p.RecoveryStart) == time.Duration(p.RequiredRecoveryMS)*time.Millisecond
}

// The current plan permits tool cleanup only. Environment health cannot
// substitute for caller evidence, including after a restart or a reset.
func (p *LoadIntervention) dimensions() (effect, recovery, coverage, reset Dimension) {
	p.RuleLoadOverlapMS = p.overlap()
	effect = Dimension{Name: "effect", Status: "unverified", Reason: "caller_path_unverified"}
	switch {
	case p.RuleLoadOverlapMS == nil:
		effect.Reason = "rule_interval_unverified"
	case *p.RuleLoadOverlapMS == 0:
		effect.Reason = "no_stable_load_overlap"
	}
	recovery = Dimension{Name: "recovery", Status: "unverified", Reason: "recovery_business_unverified"}
	coverage = Dimension{Name: "recovery_load", Status: "unverified", Reason: "recovery_window_incomplete"}
	if p.hasRecoveryLoad() {
		coverage.Status, coverage.Reason = "passed", "fresh_load_window_confirmed"
	} else {
		if p.FailureCode != "" {
			coverage.Reason = p.FailureCode
		} else if !p.verifiedWindows() {
			coverage.Reason = "load_windows_unverified"
		}
		recovery.Reason = "recovery_load_unverified"
	}
	reset = Dimension{Name: "environment_reset", Status: "not_applicable", Reason: "reset_not_requested"}
	return effect, recovery, coverage, reset
}
