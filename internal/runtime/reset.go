package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// ResetStore keeps the original producer separate from the new cleanup operation.
type ResetStore interface {
	RecoveryAttempts(context.Context, string) ([]contract.RecoveryAttempt, error)
	OriginalLoadSummary(context.Context, contract.RecoveryAttempt) (artifact.Record, bool, error)
	StoreReset(context.Context, persistence.ResetPreparation) error
	ResetUse(context.Context, string) (artifact.BoundUse, error)
}

// ResetStage reserves evidence before an optional handoff. A trusted deployment
// integration must check the live target, exclusive use, storage and writers.
// No local configuration, HTTP field or previous receipt can replace that check.
type ResetStage struct {
	// VerifyReadiness must independently verify binding continuity and the
	// services in the frozen baseline after the mount observation.
	VerifyReadiness func(context.Context, persistence.ResetTarget) (persistence.ResetReadiness, error)
	Handoff         *ResetHandoff
	Store           ResetStore
	Lifecycle       *artifact.Lifecycle
	Index           artifact.BoundUseReader
	VerifySite      func(context.Context, string, planner.Snapshot, contract.RecoveryAttempt) (contract.ResetClearance, error)
}

// Prepare may launch only its own newly confirmed reservation. Recovery
// verifies existing attempts without recreating a launch permit.
func (s *ResetStage) Prepare(ctx context.Context, run string, plan planner.Snapshot) (out error) {
	p := plan.Execution.Reset
	if s == nil || s.Store == nil || s.Index == nil || s.Lifecycle == nil || p == nil || p.Route == nil {
		return fmt.Errorf("%w: no frozen route or reset store", persistence.ErrResetPending)
	}
	attempts, err := s.Store.RecoveryAttempts(ctx, run)
	if err != nil {
		return err
	}
	var source contract.RecoveryAttempt
	var hasMount bool
	for _, a := range attempts {
		if a.OperationType == "check_mount" {
			if a.IdentityConflict {
				return persistence.ErrReceiptConflict
			}
			hasMount = true
			continue
		}
		if a.OperationType == "reset" {
			if a.IdentityConflict {
				return persistence.ErrReceiptConflict
			}
			return s.confirm(ctx, run, a.AttemptID, a.OperationID, contract.Ref{})
		}
		if !a.Reclaimed || a.IdentityConflict || a.Status != "reclaimed" {
			return fmt.Errorf("%w: producer not reclaimed", persistence.ErrResetPending)
		}
		if a.StepKey == p.Request.Step {
			source = a
		}
	}
	if hasMount {
		return persistence.ErrReceiptConflict
	}
	if s.VerifySite == nil || !recordedHandle(source) || source.RunID != run {
		return fmt.Errorf("%w: site verifier or original handle unavailable", persistence.ErrResetPending)
	}
	rec, required, err := s.Store.OriginalLoadSummary(ctx, source)
	if err != nil {
		return err
	}
	if !required || rec.Identity != (artifact.PublicationIdentity{AttemptID: source.AttemptID, OutputSlot: "summary"}) ||
		rec.Kind != (contract.Ref{ID: "load-summary", Version: "v1"}) {
		return fmt.Errorf("%w: missing original summary", persistence.ErrResetPending)
	}
	reader, err := s.Lifecycle.OpenPublished(ctx, rec)
	if err != nil {
		return err
	}
	defer func() {
		if reader != nil {
			out = errors.Join(out, reader.Close())
		}
	}()
	op := contract.OperationIntent{Action: contract.ActionStart, RunID: run, StepKey: source.StepKey, AttemptID: source.AttemptID, OperationID: source.OperationID}
	for _, step := range plan.Execution.Steps {
		if step.ID == source.StepKey {
			op.Payload = step.Intent
		}
	}
	if _, err := provider.ReadK6Summary(reader, op); err != nil {
		return err
	}
	proof, err := s.VerifySite(ctx, run, plan, source)
	if err != nil {
		return err
	}
	b := persistence.ResetPreparation{Source: source, Summary: rec, Plan: plan.PlanRef, Clearance: proof, AttemptID: recordingID(), OperationID: recordingID()}
	writeErr := s.Store.StoreReset(ctx, b)
	if writeErr != nil && !errors.Is(writeErr, persistence.ErrExecutionWriteUnknown) {
		return writeErr
	}
	if err := s.confirm(ctx, run, b.AttemptID, b.OperationID, rec.Ref); err != nil {
		return errors.Join(writeErr, err)
	}
	err = reader.Close()
	reader = nil
	if err != nil {
		return err
	}
	if s.Handoff != nil {
		return s.Handoff.send(ctx, s, b, plan)
	}
	return nil
}

func (s *ResetStage) confirm(ctx context.Context, run, attempt, operation string, expected contract.Ref) error {
	if s == nil || s.Store == nil || s.Index == nil || s.Lifecycle == nil {
		return fmt.Errorf("%w: missing reset confirmation dependencies", persistence.ErrResetPending)
	}
	u, err := s.Store.ResetUse(ctx, run)
	if err != nil {
		return err
	}
	if u.RunID != run || u.AttemptID != attempt || u.OperationID != operation || expected.Valid() && u.Ref != expected {
		return persistence.ErrReceiptConflict
	}
	reader, err := s.Lifecycle.OpenBound(ctx, s.Index, u)
	if err != nil {
		return err
	}
	return reader.Close()
}
