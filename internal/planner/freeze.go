package planner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrGenerationChanged requires a new preview before submitting.
	ErrGenerationChanged = errors.New("submission generation changed")
	// ErrCommitUnknown tells Planner to look up the specific attempted plan ID.
	ErrCommitUnknown = errors.New("plan commit outcome unknown")
	// ErrPlanUnavailable means a storage or generation result could not be confirmed.
	ErrPlanUnavailable = errors.New("plan persistence unavailable")
)

// PlanStore inserts immutable snapshots and reads committed snapshots by ID.
// Create must reject overwrites and use ErrCommitUnknown for ambiguous writes.
// Stores must preserve JSON numeric precision and all frozen fields.
type PlanStore interface {
	Create(ctx context.Context, snapshot Snapshot) error
	Find(ctx context.Context, id string) (Snapshot, error)
}

// Freezer saves an already validated execution draft, using the same generation
// before draft construction, before storage and before returning the plan.
type Freezer struct {
	Store             PlanStore
	CurrentGeneration func(context.Context) (string, error)
}

// Preview builds an execution from a saved scene and returns its reference only
// after persistence and the final generation check succeed.
func (f Freezer) Preview(ctx context.Context, build func(context.Context) (contract.Ref, Execution, error)) (PlanRef, error) {
	if f.Store == nil || f.CurrentGeneration == nil || build == nil {
		return PlanRef{}, errors.New("preview requires a plan store, generation reader and draft builder")
	}
	generation, err := f.generation(ctx)
	if err != nil {
		return PlanRef{}, err
	}
	source, execution, err := build(ctx)
	if err != nil {
		return PlanRef{}, err
	}
	if err := ctx.Err(); err != nil {
		return PlanRef{}, err
	}
	if !source.Valid() {
		return PlanRef{}, errors.New("preview requires an exact scenario version")
	}
	if err := validateExecution(execution); err != nil {
		return PlanRef{}, err
	}
	digest, err := ExecutionDigest(execution)
	if err != nil {
		return PlanRef{}, fmt.Errorf("digest execution: %w", err)
	}

	var key [16]byte
	rand.Read(key[:])
	ref := PlanRef{ID: hex.EncodeToString(key[:]), Digest: digest, Generation: generation}
	// Match the precision used by the PostgreSQL timestamp column.
	snapshot := Snapshot{PlanRef: ref, Scenario: source, CreatedAt: time.Now().UTC().Truncate(time.Microsecond), Execution: execution}
	expected, err := canonicalJSON(snapshot)
	if err != nil {
		return PlanRef{}, fmt.Errorf("encode plan snapshot: %w", err)
	}
	if err := f.recheck(ctx, generation); err != nil {
		return PlanRef{}, err
	}
	if err := f.save(ctx, snapshot, expected); err != nil {
		return PlanRef{}, err
	}
	if err := f.recheck(ctx, generation); err != nil {
		return PlanRef{}, err
	}
	return ref, nil
}

func (f Freezer) save(ctx context.Context, snapshot Snapshot, expected []byte) error {
	err := f.Store.Create(ctx, snapshot)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrCommitUnknown) {
		return fmt.Errorf("create plan: %w: %w", ErrPlanUnavailable, err)
	}
	found, err := f.Store.Find(ctx, snapshot.ID)
	if err != nil {
		return fmt.Errorf("confirm plan: %w: %w", ErrPlanUnavailable, err)
	}
	actual, err := canonicalJSON(found)
	if err != nil || !bytes.Equal(expected, actual) {
		return fmt.Errorf("confirm plan: %w: stored snapshot differs from attempted snapshot", ErrPlanUnavailable)
	}
	return nil
}

func (f Freezer) generation(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	generation, err := f.CurrentGeneration(ctx)
	if err != nil {
		return "", fmt.Errorf("read submission generation: %w: %w", ErrPlanUnavailable, err)
	}
	if generation == "" {
		return "", fmt.Errorf("read submission generation: %w: empty generation", ErrPlanUnavailable)
	}
	return generation, ctx.Err()
}

func (f Freezer) recheck(ctx context.Context, expected string) error {
	actual, err := f.generation(ctx)
	if err != nil {
		return err
	}
	if actual != expected {
		return ErrGenerationChanged
	}
	return nil
}
