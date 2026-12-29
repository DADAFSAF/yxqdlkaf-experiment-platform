package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

const frozenComparisonPayload = `{"mapping":{"keys":[{"left":"key","right":"key","type":"string"}]}}`

func TestBindComparisonUsesResolvedInputs(t *testing.T) {
	left := contract.Ref{ID: "expected", Version: "3"}
	right := contract.Ref{ID: "actual", Version: "4"}
	input := map[string]contract.Ref{"left": left, "right": right}
	data, err := bindComparisonIntent([]byte(frozenComparisonPayload), input)
	if err != nil {
		t.Fatal(err)
	}
	var op capability.ComparisonIntent
	if err := json.Unmarshal(data, &op); err != nil || op.Left == nil || *op.Left != left || op.Right == nil || *op.Right != right {
		t.Fatalf("wrong original inputs: %+v %v", op, err)
	}
	if _, err := bindComparisonIntent(data, input); err == nil {
		t.Fatal("accepted prebound operation as a frozen plan")
	}
	delete(input, "right")
	if _, err := bindComparisonIntent([]byte(frozenComparisonPayload), input); err == nil {
		t.Fatal("accepted incomplete inputs")
	}
}

type comparisonTestWorkspace struct {
	body string
	err  error
}

func (w comparisonTestWorkspace) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	if w.err != nil {
		return nil, w.err
	}
	return io.NopCloser(strings.NewReader(w.body)), nil
}

type comparisonTestPublisher struct{}

func (comparisonTestPublisher) Publish(context.Context, artifact.PublicationSpec, io.Reader, int64) (artifact.Record, error) {
	return artifact.Record{Ref: contract.Ref{ID: "difference", Version: "1"}}, nil
}

const comparisonResultBody = `{"summary":{"left_rows":1,"right_rows":0,"left_invalid_key_rows":0,"right_invalid_key_rows":0,"missing_keys":1,
  "extra_keys":0,"pending_keys":0,"left_duplicate_keys":0,"right_duplicate_keys":0,"left_extra_duplicate_rows":0,
  "right_extra_duplicate_rows":0,"field_compared_keys":0,"field_difference_keys":0,"field_difference_items":0},
  "key_mapping":[{"left":"key","right":"key","type":"string"}],"invalid_key_lines":{"left":[],"right":[]},
  "differences":[{"key":["B"],"left_rows":1,"right_rows":0,"presence":"missing"}]}`

func TestComparisonCollectionKeepsResultAndDistinguishesReadFailure(t *testing.T) {
	input := map[string]contract.Ref{"left": {ID: "expected", Version: "1"}, "right": {ID: "actual", Version: "1"}}
	data, err := bindComparisonIntent([]byte(frozenComparisonPayload), input)
	if err != nil {
		t.Fatal(err)
	}
	op := contract.OperationIntent{RunID: "run", AttemptID: "attempt", OperationID: "op", Payload: data}
	ref := executor.ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "original"}
	service := TrafficRuntime{ComparisonCollector: provider.ComparisonCollector{Artifacts: comparisonTestPublisher{}}}
	var result persistence.TrafficCompletion
	service.ComparisonCollector.Executor = comparisonTestWorkspace{body: comparisonResultBody}
	if err := service.collectComparison(t.Context(), op, ref, &result); err != nil || result.Comparison == nil || result.Comparison.Missing != 1 ||
		result.Slot != "result" || result.Output.ID != "difference" || result.FailureCode != "" {
		t.Fatalf("unexpected original result: %+v %v", result, err)
	}
	result = persistence.TrafficCompletion{}
	service.ComparisonCollector.Executor = comparisonTestWorkspace{err: fs.ErrNotExist}
	if err := service.collectComparison(t.Context(), op, ref, &result); err != nil || result.FailureCode != "comparison_output_invalid" || result.Output.Valid() {
		t.Fatalf("missing output must be recorded as invalid: %+v %v", result, err)
	}
	offline := errors.New("storage unavailable")
	result = persistence.TrafficCompletion{}
	service.ComparisonCollector.Executor = comparisonTestWorkspace{err: offline}
	if err := service.collectComparison(t.Context(), op, ref, &result); !errors.Is(err, offline) || result.FailureCode != "" {
		t.Fatalf("unresolved output read must not record definitive result: %+v %v", result, err)
	}
}

type comparisonRestartLedger struct {
	trafficRecoveryFixture
	record artifact.Record
}

func (s *comparisonRestartLedger) OriginalDataOutput(_ context.Context, a contract.RecoveryAttempt, slot string) (artifact.Record, int, error) {
	if a.AttemptID != s.record.Identity.AttemptID || slot != "result" {
		return artifact.Record{}, 0, artifact.ErrIntegrity
	}
	return s.record, 0, nil
}

func (*comparisonRestartLedger) DataExitPayload(context.Context, contract.RecoveryAttempt) ([]byte, bool, error) {
	panic("indexed result must not be recollected")
}

func TestComparisonRestartCleansAfterCommit(t *testing.T) {
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	idx := &loadPublication{}
	publisher, err := artifact.NewPublisher(store, idx)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(publisher, idx)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := publisher.Publish(t.Context(), artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: "a", OutputSlot: "result"},
		Kind:     capability.ComparisonResultRef, OriginalName: "result.json",
	}, strings.NewReader(comparisonResultBody), 4096)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &comparisonRestartLedger{record: rec}
	binding := recoveryTestBinding()
	binding.ProviderImplementation = contract.Ref{ID: capability.ComparisonImplementation, Version: "v1"}
	step := planner.ExecutionStep{
		ID: "record", Capability: capability.ComparisonRef, AdapterContract: originalSteps.adapters[capability.ComparisonRef],
		Binding: binding, Intent: []byte(frozenComparisonPayload),
	}
	a := contract.RecoveryAttempt{
		RunID: "run", StepKey: step.ID, AttemptID: "a", OperationID: "op", OperationType: "start",
		StartRecorded: true, Handle: "local", Reclaimed: true, BindingDigest: binding.ContractDigest,
		Provider: binding.ProviderImplementation, Executor: binding.ExecutorImplementation,
	}
	released, cleaned := false, false
	recovery := TrafficRecovery{
		Plans: frozenPolicyPlan{step}, Store: ledger, Lifecycle: life,
		ReleaseOriginal: func(contract.RecoveryAttempt) error { released = true; return nil },
		CleanOriginal: func(original contract.RecoveryAttempt) error {
			if !released || cleaned || original.OperationID != a.OperationID || len(ledger.steps) != 1 || ledger.steps[0].Output != rec.Ref || ledger.finished {
				t.Fatal("comparison cleanup outside its post-commit window")
			}
			cleaned = true
			return nil
		},
	}
	// Interrupt immediately after the original bytes pass verification.
	// The next sweep must still be able to recover and release the same output.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := comparisonRecovery
	interrupted.verify = func(ctx context.Context, reader io.Reader, s planner.ExecutionStep, rows int, result *persistence.TrafficCompletion) error {
		err := comparisonRecovery.verify(ctx, reader, s, rows, result)
		cancel()
		return err
	}
	result := persistence.TrafficCompletion{RunID: a.RunID, StepKey: step.ID, AttemptID: a.AttemptID}
	err = interrupted.recover(recovery, ctx, a, step, &result, false)
	if !errors.Is(err, context.Canceled) || released || cleaned || len(ledger.steps) != 0 {
		t.Fatalf("cancelled verification: release=%v cleanup=%v err=%v", released, cleaned, err)
	}
	err = recovery.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{a}}})
	if err != nil || !cleaned || !ledger.finished {
		t.Fatalf("comparison cleanup=%v finished=%v: %v", cleaned, ledger.finished, err)
	}
}
