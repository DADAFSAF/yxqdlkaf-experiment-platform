package planner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestPreviewPersistenceAndGeneration(t *testing.T) {
	tests := []struct {
		name        string
		generations []string
		commitError error
		save        bool
		tamper      bool
		want        error
		writes      int
		reads       int
	}{
		{name: "confirmed commit", generations: []string{"g1", "g1", "g1"}, save: true, writes: 1},
		{name: "response lost after commit", generations: []string{"g1", "g1", "g1"}, commitError: ErrCommitUnknown, save: true, writes: 1, reads: 1},
		{name: "generation changed before commit", generations: []string{"g1", "g2"}, want: ErrGenerationChanged},
		{name: "generation changed after commit", generations: []string{"g1", "g1", "g2"}, save: true, want: ErrGenerationChanged, writes: 1},
		{name: "generation unavailable after commit", generations: []string{"g1", "g1", ""}, save: true, want: ErrPlanUnavailable, writes: 1},
		{name: "definite failure", generations: []string{"g1", "g1"}, commitError: errors.New("insert rejected"), want: ErrPlanUnavailable, writes: 1},
		{name: "commit cannot be confirmed", generations: []string{"g1", "g1"}, commitError: ErrCommitUnknown, want: ErrPlanUnavailable, writes: 1, reads: 1},
		{name: "lookup returned a different source", generations: []string{"g1", "g1"}, commitError: ErrCommitUnknown, save: true, tamper: true, want: ErrPlanUnavailable, writes: 1, reads: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &previewStore{save: tc.save, failure: tc.commitError, tamper: tc.tamper}
			checks := 0
			freezer := Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) {
				if checks >= len(tc.generations) {
					t.Fatal("unexpected extra generation check")
				}
				value := tc.generations[checks]
				checks++
				return value, nil
			}}
			ref, err := freezer.Preview(t.Context(), func(context.Context) (contract.Ref, Execution, error) {
				if checks != 1 {
					t.Fatal("generation must be captured before reading source")
				}
				return contract.Ref{ID: "scenario", Version: "v1"}, testExecution(), nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("preview error %v, want %v", err, tc.want)
			}
			if store.writes != tc.writes || store.reads != tc.reads || checks != len(tc.generations) {
				t.Fatalf("writes %d reads %d generation checks %d", store.writes, store.reads, checks)
			}
			if tc.want != nil && ref != (PlanRef{}) {
				t.Fatalf("unconfirmed plan leaked reference %+v", ref)
			}
			if tc.want == nil && (ref.ID == "" || ref != store.snapshot.PlanRef) {
				t.Fatalf("expected stored reference, got %+v", ref)
			}
		})
	}
}

func TestExecutionDigestPreservesMeaningAndPrecision(t *testing.T) {
	first := testExecution()
	second := testExecution()
	first.Steps[0].Intent = json.RawMessage(`{"duration":50,"items":[9007199254740993,-0]}`)
	second.Steps[0].Intent = json.RawMessage(`{"items":[9007199254740993.0,0e99],"duration":5e1}`)
	expected, err := ExecutionDigest(first)
	if err != nil {
		t.Fatal(err)
	}
	equivalent, err := ExecutionDigest(second)
	if err != nil || equivalent != expected {
		t.Fatalf("equivalent payload changed digest %s to %s (%v)", expected, equivalent, err)
	}
	second.Steps[0].Intent = json.RawMessage(`{"duration":50,"items":[9007199254740992,0]}`)
	changed, err := ExecutionDigest(second)
	if err != nil || changed == expected {
		t.Fatalf("integer change lost at canonicalization: %s (%v)", changed, err)
	}
	second.Steps[0].Intent = first.Steps[0].Intent
	second.Steps[0].Target.Revision = "node-replaced"
	changed, err = ExecutionDigest(second)
	if err != nil || changed == expected {
		t.Fatalf("changed target revision reused digest: %s (%v)", changed, err)
	}
}

func testExecution() Execution {
	version := contract.Ref{ID: "record", Version: "v1"}
	identity := TargetIdentity{Authority: "test-registration", ResourceID: "node", Revision: "boot-1"}
	return Execution{SchemaVersion: PlanSchemaVersion, ProjectID: "project", BudgetMS: 60_000, Steps: []ExecutionStep{{
		ID: "record", Capability: version, AdapterContract: version, Target: identity, BudgetMS: 30_000,
		Intent: json.RawMessage(`{"kind":"record"}`),
		Binding: ExecutionBinding{
			Provider: version, ProviderImplementation: version, ExecutorImplementation: version,
			Location: identity, ExecutionMode: "process", ContractDigest: strings.Repeat("a", 64),
			ToolArtifactSHA256: strings.Repeat("b", 64),
		},
	}}}
}

type previewStore struct {
	save     bool
	failure  error
	tamper   bool
	snapshot Snapshot
	writes   int
	reads    int
}

func (s *previewStore) Create(_ context.Context, snapshot Snapshot) error {
	s.writes++
	if s.save {
		s.snapshot = snapshot
	}
	return s.failure
}

func (s *previewStore) Find(_ context.Context, id string) (Snapshot, error) {
	s.reads++
	if id != s.snapshot.ID {
		return Snapshot{}, errors.New("plan not found")
	}
	result := s.snapshot
	if s.tamper {
		result.Scenario.Version = "unexpected"
	}
	return result, nil
}

func TestDigestKeepsToolIdentitySeparateFromSelection(t *testing.T) {
	e := testExecution()
	initial, err := ExecutionDigest(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, basis := range []SelectionBasis{DefaultProvider, ExplicitProvider, UniqueProvider} {
		e.Steps[0].Basis = basis
		if got, err := ExecutionDigest(e); err != nil || got != initial || e.Steps[0].Basis != basis {
			t.Fatalf("basis %s changed execution or was erased: %v", basis, err)
		}
	}
	originalSHA := e.Steps[0].Binding.ToolArtifactSHA256
	e.Steps[0].Binding.ToolArtifactSHA256 = strings.Repeat("c", 64)
	if changed, err := ExecutionDigest(e); err != nil || changed == initial {
		t.Fatal("same contract with a different executable must change the execution digest", err)
	}
	e.Steps[0].Binding.ToolArtifactSHA256 = originalSHA
	e.Steps[0].Binding.Provider.Version = "v2"
	if changed, err := ExecutionDigest(e); err != nil || changed == initial {
		t.Fatal("changed tool version must change execution digest", err)
	}
}
