package experiment

import (
	"context"
	"errors"
	"net/http"
	"time"
)

func (s *Service) execute(ctx context.Context, active *job, run Run) {
	defer active.cancel()
	err := s.runHTTP503(ctx, active, &run)
	if run.RuleIntent {
		s.cleanup(active, &run)
	}
	switch {
	case errors.Is(err, context.Canceled):
		run.Status = cancelled
		run.Error = "experiment stopped"
	case err != nil:
		run.Status = failed
		run.Error = err.Error()
	case run.Cleanup == "unverified":
		run.Status = failed
	default:
		run.Status = completed
	}
	s.finish(ctx, active, &run)
}

func (s *Service) runHTTP503(ctx context.Context, active *job, run *Run) error {
	run.Status = baseline
	if err := s.update(active, run); err != nil {
		return errors.New("could not journal baseline stage")
	}
	baseline := s.probe(ctx, run.Parameters.ClientTimeoutMS, http.StatusOK)
	run.Baseline = &baseline
	if err := ctx.Err(); err != nil {
		return err
	}
	if !baseline.passed() {
		return errors.New("baseline HTTP status did not match")
	}

	run.RuleIntent = true
	run.Cleanup = "pending"
	if err := s.update(active, run); err != nil {
		run.RuleIntent = false
		run.Cleanup = "not_needed"
		return errors.New("could not journal fixture rule intent")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ruleStartedAt := time.Now()
	if err := s.fixture.Enable(run.ID, milliseconds(run.Parameters.RuleTTLMS)); err != nil {
		return errors.New("fixture rejected the rule")
	}
	injection := s.probe(ctx, run.Parameters.ClientTimeoutMS, http.StatusServiceUnavailable)
	run.Injection = &injection
	if err := ctx.Err(); err != nil {
		return err
	}
	if !injection.passed() {
		return errors.New("injected HTTP status did not match")
	}
	run.Status = injected
	if err := s.update(active, run); err != nil {
		return errors.New("could not journal injection evidence")
	}

	holdUntil := ruleStartedAt.Add(milliseconds(run.Parameters.InjectionDurationMS))
	timer := time.NewTimer(time.Until(holdUntil))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) cleanup(active *job, run *Run) {
	run.Status = cleaning
	_ = s.update(active, run) // Revocation must proceed even if the phase write fails.
	if err := s.fixture.Disable(run.ID); err != nil {
		run.Cleanup = "unverified"
		run.CleanupError = "could not revoke the owned fixture rule"
		return
	}
	recovery := s.probe(context.Background(), run.Parameters.ClientTimeoutMS, http.StatusOK)
	run.Recovery = &recovery
	if !recovery.passed() {
		run.Cleanup = "unverified"
		run.CleanupError = "recovery HTTP status did not match"
		return
	}
	run.Cleanup = "verified"
}

func (s *Service) probe(ctx context.Context, timeoutMS, expected int) Evidence {
	ctx, cancel := context.WithTimeout(ctx, milliseconds(timeoutMS))
	defer cancel()
	actual, err := s.fixture.Probe(ctx)
	evidence := Evidence{At: time.Now().UTC(), ExpectedStatus: expected, ActualStatus: actual}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		evidence.Error = "HTTP probe timed out"
	case errors.Is(ctx.Err(), context.Canceled):
		evidence.Error = "HTTP probe cancelled"
	case err != nil:
		evidence.Error = "HTTP probe failed"
	}
	return evidence
}

func milliseconds(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }
