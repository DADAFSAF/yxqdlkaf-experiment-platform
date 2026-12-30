package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type mixedIndex struct {
	handoffIndex
	files map[contract.Ref]artifact.LifecycleRecord
}

func (i *mixedIndex) FindLifecycle(_ context.Context, ref contract.Ref) (artifact.LifecycleRecord, error) {
	return i.files[ref], nil
}

func (i *mixedIndex) ChangeAvailability(_ context.Context, ref contract.Ref, from, to artifact.Availability) error {
	file, found := i.files[ref]
	if !found || file.State != from {
		return artifact.ErrLifecycleChanged
	}
	file.State = to
	file.Available = false
	i.files[ref] = file
	return nil
}

type mixedStore struct {
	captureTestStore
	ExecutionRouter
	writes, calls, starts atomic.Int32
	saved                 contract.OperationIntent
	inputs                []artifact.ProtectedInput
	checking              chan struct{}
	resume                chan error
}

func (s *mixedStore) StoreIntent(_ context.Context, op contract.OperationIntent, in []artifact.ProtectedInput) error {
	s.writes.Add(1)
	s.saved = op
	s.inputs = slices.Clone(in)
	return contract.ErrIntentCommitUnknown
}

func (s *mixedStore) ConfirmIntent(ctx context.Context, op contract.OperationIntent, in []artifact.ProtectedInput) error {
	close(s.checking)
	if op.OperationID != s.saved.OperationID || !slices.Equal(in, s.inputs) {
		return errors.New("changed operation")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-s.resume:
		return err
	}
}

func (s *mixedStore) RecordCall(context.Context, contract.ExecutionCall) error {
	s.calls.Add(1)
	return nil
}

func (s *mixedStore) Start(context.Context, contract.StartCall) (contract.StartReceipt, error) {
	s.starts.Add(1)
	return contract.StartReceipt{Delivery: contract.NotDispatched, ObservedAt: time.Now()}, errors.New("stop at router")
}

type mixedFixture struct {
	index               *mixedIndex
	life                *artifact.Lifecycle
	old, current, newer contract.Ref
	step                planner.ExecutionStep
	before              []byte
}

func prepareMixedInputs(t *testing.T, mode string) mixedFixture {
	t.Helper()
	root := t.TempDir()
	local, err := artifact.OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	index := &mixedIndex{files: map[contract.Ref]artifact.LifecycleRecord{}}
	publish := func(id, version, data string) contract.Ref {
		body, err := local.Publish(t.Context(), strings.NewReader(data), 100, nil)
		if err != nil {
			t.Fatal(err)
		}
		ref := contract.Ref{ID: id, Version: version}
		index.files[ref] = artifact.LifecycleRecord{Record: artifact.Record{Ref: ref, Body: body, Available: true}, State: artifact.Available}
		return ref
	}
	old := publish("baseline", "1", "old")
	current := publish("generated", "1", "new")
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	tool := contract.Ref{ID: "test", Version: "v1"}
	step := planner.ExecutionStep{ID: "compare", Capability: capability.ComparisonRef, AdapterContract: originalSteps.adapters[capability.ComparisonRef], Intent: []byte(frozenComparisonPayload),
		Binding: planner.ExecutionBinding{ProviderImplementation: tool, ExecutorImplementation: tool, ContractDigest: "digest"},
		Inputs:  map[string]scenario.Source{"left": {Artifact: &old}, "right": {Step: "generate", Output: "dataset"}}}
	before, err := json.Marshal(step)
	if err != nil {
		t.Fatal(err)
	}
	newer := publish("baseline", "2", "two")
	if mode == "replaced" {
		if err := os.WriteFile(filepath.Join(root, "objects", index.files[old].Body.Key+".body"), []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return mixedFixture{index, life, old, current, newer, step, before}
}

func TestMixedInputLaunchBarrier(t *testing.T) {
	for _, mode := range []string{"confirmed", "replaced", "interrupted", "timeout", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			f := prepareMixedInputs(t, mode)
			index, life, step := f.index, f.life, f.step
			old, current, newer, before := f.old, f.current, f.newer, f.before
			result := persistence.TrafficCompletion{RunID: "run", StepKey: "generate", AttemptID: "a", Output: current, Slot: "dataset"}
			d := decideDependencies(step, map[string]persistence.TrafficCompletion{"generate": result}, nil)
			if d.waiting || d.blockedBy != nil || d.inputs["left"] != old || d.inputs["right"] != current {
				t.Fatal(d)
			}
			ledger := &mixedStore{checking: make(chan struct{}), resume: make(chan error, 1)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := TrafficRuntime{Parent: ctx, Store: ledger, Lifecycle: life, Dispatch: RecordedDispatch{Ledger: ledger, Router: ledger}}
			deadline := time.Now().Add(5 * time.Second)
			ctl := &trafficRunControl{gate: testStartGate(t, deadline, nil)}
			worker := &stepResult{}
			done := make(chan error, 1)
			go func() {
				done <- r.executeTrafficStep(ctx, stepExecution{run: persistence.AcceptedRun{RunID: "run", Deadline: deadline}, step: step, inputs: d.inputs, worker: worker, control: ctl, deadline: deadline})
			}()
			if mode == "replaced" {
				if err := <-done; err != nil || worker.completion.FailureCode != "input_unavailable" || ledger.writes.Load() != 0 || ledger.starts.Load() != 0 {
					t.Fatal(err, worker.completion)
				}
				if index.files[old].State != artifact.Corrupt || index.files[newer].State != artifact.Available || index.files[current].State != artifact.Available {
					t.Fatal("corruption must only affect the original input version")
				}
				return
			}
			select {
			case <-ledger.checking:
			case err := <-done:
				t.Fatal("no use confirmation", err)
			case <-time.After(6 * time.Second):
				t.Fatal("blocked")
			}
			if ledger.calls.Load() != 0 || ledger.starts.Load() != 0 || ledger.writes.Load() != 1 || len(ledger.inputs) != 2 {
				t.Fatal("early dispatch or wrong input count")
			}
			for _, in := range ledger.inputs {
				if in.Ref != d.inputs[in.Slot] || in.Body != index.files[in.Ref].Body {
					t.Fatal(in)
				}
				if err := life.Cleanup(ctx, in.Ref); !errors.Is(err, artifact.ErrArtifactInUse) {
					t.Fatal("lost protection", err)
				}
			}
			var payload capability.ComparisonIntent
			if err := json.Unmarshal(ledger.saved.Payload, &payload); err != nil || payload.Left == nil || *payload.Left != old || payload.Right == nil || *payload.Right != current {
				t.Fatal(payload, err)
			}
			want := int32(0)
			var failure error
			switch mode {
			case "confirmed":
				want = 1
			case "interrupted":
				failure = errors.New("unconfirmed use")
			case "timeout":
				failure = context.DeadlineExceeded
			case "cancelled":
				cancel()
				failure = context.Canceled
			}
			ledger.resume <- failure
			err := <-done
			after, e := json.Marshal(step)
			if failure != nil && !errors.Is(err, failure) || ledger.calls.Load() != want || ledger.starts.Load() != want || ledger.writes.Load() != 1 || e != nil || !slices.Equal(before, after) {
				t.Fatalf("err %v calls %d starts %d", err, ledger.calls.Load(), ledger.starts.Load())
			}
		})
	}
}
