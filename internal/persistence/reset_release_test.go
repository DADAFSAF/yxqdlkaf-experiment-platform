package persistence

import (
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestResetReadinessIdentityAndExpiry(t *testing.T) {
	now := time.Now().UTC()
	target := ResetTarget{RunID: "r", CheckDeadline: now.Add(time.Second), PriorProof: contract.Ref{ID: "exclusive", Version: "1"}, Observation: contract.MountObservation{CheckedAt: now.Add(-time.Second)}}
	original := ResetReadiness{Target: target, Proof: contract.Ref{ID: "post", Version: "1"}, CheckedAt: now, ValidUntil: now.Add(time.Second), ContinuousBinding: true, ServicesReady: true}
	if !original.validFor(target, now) {
		t.Fatal("valid readiness rejected")
	}
	past := original
	past.Target.CheckDeadline = now
	if past.validFor(past.Target, now) {
		t.Fatal("proof TTL extended the original check budget")
	}
	for name, change := range map[string]func(*ResetReadiness){
		"reused proof":            func(p *ResetReadiness) { p.Proof = target.PriorProof },
		"other machine":           func(p *ResetReadiness) { p.Target.Machine.ID = "other" },
		"other run":               func(p *ResetReadiness) { p.Target.RunID = "other" },
		"other mount query":       func(p *ResetReadiness) { p.Target.MountQuery = "other" },
		"other lease":             func(p *ResetReadiness) { p.Target.Lease.Revision = "other" },
		"discontinuous ownership": func(p *ResetReadiness) { p.ContinuousBinding = false },
		"service down":            func(p *ResetReadiness) { p.ServicesReady = false },
		"older than probe":        func(p *ResetReadiness) { p.CheckedAt = now.Add(-time.Minute) },
		"future":                  func(p *ResetReadiness) { p.CheckedAt = now.Add(time.Millisecond) },
		"expired":                 func(p *ResetReadiness) { p.ValidUntil = now },
	} {
		p := original
		change(&p)
		if p.validFor(target, now) {
			t.Errorf("accepted %s", name)
		}
	}
}
