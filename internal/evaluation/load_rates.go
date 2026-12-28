package evaluation

import "time"

// LoadRates pins two equal spans of complete, verified samples around one intervention.
type LoadRates struct {
	StartSeq int64          `json:"fault_start_seq"`
	WidthMS  int64          `json:"width_ms"`
	Before   ResponseCounts `json:"before"`
	Recovery ResponseCounts `json:"recovery"`
}

type ResponseCounts struct {
	First     int64 `json:"first_seq"`
	Last      int64 `json:"last_seq"`
	Count     int64 `json:"count"`
	Failed    int64 `json:"failed"`
	Responses int64 `json:"responses"`
}

// Add aggregates counts, never averages per-window percentages.
func (c *ResponseCounts) Add(seq, failed, responses int64) {
	if c.Count == 0 {
		c.First = seq
	}
	c.Last = seq
	c.Count++
	if c.Responses < 0 || responses < 0 || failed < 0 || failed > responses || responses > (1<<53-1)-c.Responses {
		c.Responses = -1
		return
	}
	c.Failed += failed
	c.Responses += responses
}

func (c ResponseCounts) valid() bool {
	return c.First > 0 && c.Last >= c.First && c.Count > 0 && c.Count <= c.Last-c.First+1 &&
		(c.Count != 1 || c.First == c.Last) && c.Responses > 0 && c.Responses <= 1<<53-1 && c.Failed >= 0 && c.Failed <= c.Responses
}

// RateSpan requires evidence for both phases and a confirmed intervention.
func (p *LoadIntervention) RateSpan(phase string) (ResponseCounts, time.Time, time.Duration, bool) {
	var empty ResponseCounts
	if p == nil || !p.hasRecoveryLoad() || p.Windows.Rates == nil || p.RuleAcceptedAt.IsZero() || !p.RuleMatchedAt.After(p.RuleAcceptedAt) {
		return empty, time.Time{}, 0, false
	}
	r := p.Windows.Rates
	a, b := r.Before, r.Recovery
	if !a.valid() || !b.valid() || a.First != p.Windows.FirstSeq || a.Last >= r.StartSeq || b.First <= r.StartSeq || b.Last > p.Windows.LastSeq || a.Count != b.Count || r.WidthMS <= 0 || r.WidthMS > p.RequiredRecoveryMS/a.Count || p.Windows.Count > int64((1<<63-1)/time.Millisecond)/r.WidthMS {
		return empty, time.Time{}, 0, false
	}
	width := time.Duration(r.WidthMS) * time.Millisecond
	span := time.Duration(a.Count) * width
	if p.StableEnd.Sub(p.StableStart) != time.Duration(p.Windows.Count)*width || p.StableStart.Add(span).After(p.RuleAcceptedAt) || p.RecoveryStart.Sub(p.StableStart)%width != 0 {
		return empty, time.Time{}, 0, false
	}
	// Other events may be interleaved, but each window and the fault start
	// need distinct sequence numbers. Both spans are anchored at their start.
	offset := int64(p.RecoveryStart.Sub(p.StableStart) / width)
	between := offset - a.Count
	after := p.Windows.Count - offset - b.Count
	if between < 0 || between > b.First-a.Last-2 || after < 0 || after > p.Windows.LastSeq-b.Last ||
		(after == 0 && b.Last != p.Windows.LastSeq) {
		return empty, time.Time{}, 0, false
	}
	switch phase {
	case "before":
		return a, p.StableStart.UTC(), span, true
	case "recovery":
		return b, p.RecoveryStart.UTC(), span, true
	}
	return empty, time.Time{}, 0, false
}
