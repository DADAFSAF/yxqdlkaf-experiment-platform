package evaluation

import (
	"testing"
	"time"
)

func TestInterventionEvidence(t *testing.T) {
	at := func(ms int) time.Time { return time.UnixMilli(int64(ms)).UTC() }
	good := LoadIntervention{
		Windows:     &WindowCheck{Status: "verified", Count: 11, FirstSeq: 2, LastSeq: 15},
		StableStart: at(1000), StableEnd: at(6500), RuleAcceptedAt: at(2000),
		RuleMatchedAt: at(5000), RemovalConfirmedAt: at(5100),
		RecoveryStart: at(5500), RecoveryEnd: at(6500), RequiredRecoveryMS: 1000,
		LoadStopConfirmedAt: at(6900),
	}
	for _, tc := range []struct {
		name     string
		modify   func(*LoadIntervention)
		overlap  int64 // -1 means missing
		coverage string
	}{
		{"missing observation proof", func(p *LoadIntervention) { p.Windows = nil }, -1, "unverified"},
		{"disputed observations", func(p *LoadIntervention) { p.Windows = &WindowCheck{Status: "unverified"} }, -1, "unverified"},
		{"complete", func(*LoadIntervention) {}, 3000, "passed"},
		{"partial", func(p *LoadIntervention) { p.StableStart = at(3500) }, 1500, "passed"},
		{"adjacent", func(p *LoadIntervention) { p.StableStart = at(5000) }, 0, "passed"},
		{"missing match", func(p *LoadIntervention) { p.RuleMatchedAt = time.Time{} }, -1, "passed"},
		{"missing removal", func(p *LoadIntervention) { p.RemovalConfirmedAt = time.Time{} }, -1, "unverified"},
		{"match after removal", func(p *LoadIntervention) { p.RuleMatchedAt = at(5300) }, -1, "unverified"},
		{"gap", func(p *LoadIntervention) { p.StableEnd = at(3900) }, 1900, "unverified"},
		{"straddled removal", func(p *LoadIntervention) { p.RemovalConfirmedAt = at(5501) }, 3000, "unverified"},
		{"early stop", func(p *LoadIntervention) { p.LoadStopConfirmedAt = at(6499) }, 3000, "unverified"},
		{"no stop", func(p *LoadIntervention) { p.LoadStopConfirmedAt = time.Time{} }, 3000, "unverified"},
		{"short window", func(p *LoadIntervention) { p.RecoveryEnd = at(6499) }, 3000, "unverified"},
		{"interrupted", func(p *LoadIntervention) { p.FailureCode = "storage_outage" }, 3000, "unverified"},
		{"missing span", func(p *LoadIntervention) { p.StableStart = time.Time{} }, -1, "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := good
			tc.modify(&p)
			effect, recovery, coverage, reset := p.dimensions()
			if effect.Status != "unverified" || recovery.Status != "unverified" || reset.Reason != "reset_not_requested" || coverage.Status != tc.coverage {
				t.Fatalf("unexpected dimensions %+v %+v %+v %+v", effect, recovery, coverage, reset)
			}
			if tc.overlap < 0 {
				if p.RuleLoadOverlapMS != nil || effect.Reason != "rule_interval_unverified" {
					t.Fatal("missing interval was measured")
				}
			} else if p.RuleLoadOverlapMS == nil || *p.RuleLoadOverlapMS != tc.overlap || (tc.overlap == 0) != (effect.Reason == "no_stable_load_overlap") {
				t.Fatalf("incorrect overlap %+v", p)
			}
		})
	}
}

func TestRateSpanRequiresMatchedWindows(t *testing.T) {
	at := func(ms int) time.Time { return time.UnixMilli(int64(ms)).UTC() }
	var a, b ResponseCounts
	a.Add(1, 0, 10)
	a.Add(2, 1, 90)
	b.Add(8, 2, 150)
	b.Add(9, 2, 50)
	rates := LoadRates{StartSeq: 3, WidthMS: 500, Before: a, Recovery: b}
	p := LoadIntervention{Windows: &WindowCheck{Status: "verified", FirstSeq: 1, LastSeq: 9, Count: 6, Rates: &rates}, StableStart: at(1000), StableEnd: at(4000), RuleAcceptedAt: at(2000), RuleMatchedAt: at(2500), RemovalConfirmedAt: at(3000), LoadStopConfirmedAt: at(4100), RecoveryStart: at(3000), RecoveryEnd: at(4000), RequiredRecoveryMS: 1000}
	for _, phase := range []string{"before", "recovery"} {
		x, start, span, ok := p.RateSpan(phase)
		if !ok || span != time.Second || (phase == "before" && (!start.Equal(at(1000)) || x.Failed != 1 || x.Responses != 100)) || (phase == "recovery" && (!start.Equal(at(3000)) || x.Failed != 4 || x.Responses != 200)) {
			t.Fatal(phase, x, start, span)
		}
	}
	for _, change := range []func(*LoadRates){
		func(r *LoadRates) { r.StartSeq = 2 },
		func(r *LoadRates) { r.Before.Responses = 0; r.Before.Failed = 0 },
		func(r *LoadRates) { r.Recovery.Count = 1 },
		// Both sides claim one sample but still name two different events.
		func(r *LoadRates) { r.Before.Count, r.Recovery.Count = 1, 1 },
		// Two intermediate windows and the intervention must fit between the phases.
		func(r *LoadRates) { r.Recovery.First = 5 },
		// Recovery covers the final window, so its last event must match.
		func(r *LoadRates) { r.Recovery.First, r.Recovery.Last = 7, 8 },
		func(r *LoadRates) { r.WidthMS = 501 },
	} {
		bad := rates
		change(&bad)
		p.Windows.Rates = &bad
		for _, phase := range []string{"before", "recovery"} {
			if _, _, _, ok := p.RateSpan(phase); ok {
				t.Errorf("%s accepted invalid pair %+v", phase, bad)
			}
		}
	}
	// A shorter comparison may leave a trailing recovery sample. Extra
	// unrelated events between samples do not invalidate either phase.
	short := rates
	short.Before.Count, short.Before.Last = 1, short.Before.First
	short.Recovery.Count, short.Recovery.Last = 1, short.Recovery.First
	p.Windows.Rates = &short
	if _, _, d, ok := p.RateSpan("recovery"); !ok || d != 500*time.Millisecond {
		t.Fatal("valid shorter matched spans rejected")
	}
	short.Recovery.First, short.Recovery.Last = 9, 9
	if _, _, _, ok := p.RateSpan("before"); ok {
		t.Fatal("no event left for the trailing recovery sample")
	}
	p.Windows.Rates = &rates
	p.Windows.Status = "unverified"
	if _, _, _, ok := p.RateSpan("recovery"); ok {
		t.Fatal("unverified window")
	}
}
