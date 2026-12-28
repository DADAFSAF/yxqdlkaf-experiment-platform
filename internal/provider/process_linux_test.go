package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type blockedTranslation struct{}

func (blockedTranslation) Prepare(ctx context.Context, _ contract.OperationIntent) (executor.ProcessSpec, error) {
	<-ctx.Done()
	return executor.ProcessSpec{}, ctx.Err()
}

func TestTranslationFailureTimestamp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		until := time.Now().Add(time.Second)
		ctx, cancel := context.WithDeadline(t.Context(), until)
		defer cancel()
		p := Process{strategy: blockedTranslation{}}
		c := contract.StartCall{RequestID: "request", Permit: livePermit{deadline: until}, Intent: contract.OperationIntent{
			Action: contract.ActionStart, RunID: "run", AttemptID: "attempt", OperationID: "original",
		}}
		got, err := p.Start(ctx, c)
		if !errors.Is(err, context.DeadlineExceeded) || got.Delivery != contract.NotDispatched ||
			!got.ObservedAt.Equal(until) || got.Timing != (contract.LaunchTiming{}) ||
			got.RequestID != c.RequestID || got.OperationID != c.Intent.OperationID || got.AttemptID != c.Intent.AttemptID || got.RunID != c.Intent.RunID {
			t.Fatalf("refusal=%+v err=%v", got, err)
		}
	})
}

func TestOriginalProcessControlThroughDispatcher(t *testing.T) {
	cgroup := os.Getenv("PG_V3_TEST_CGROUP")
	if cgroup == "" {
		t.Skip("requires a delegated cgroup v2 test subtree")
	}
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := executor.NewLocalProcesses(pool, workspace, cgroup, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	native := "/bin/sleep"
	data, err := os.ReadFile(native)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	strategy := sleepFixture{native: native, hash: hash, size: int64(len(data))}
	starter, err := NewProcess(driver, strategy)
	if err != nil {
		t.Fatal(err)
	}
	providerRef := contract.Ref{ID: "native", Version: "v1"}
	executorRef := contract.Ref{ID: "linux-process", Version: "v1"}
	binding := dispatch.Binding{Provider: providerRef, Executor: executorRef, Digest: "original-contract"}
	router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{
		binding: {Start: starter, Control: starter},
	}, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil },
		func(context.Context, contract.ControlCall) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	withdrawn := make(chan struct{})
	start := contract.StartCall{RequestID: "start", Permit: livePermit{deadline, withdrawn}, Intent: contract.OperationIntent{
		RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "operation",
		Action: contract.ActionStart, Provider: providerRef, Executor: executorRef, BindingDigest: binding.Digest,
		Binding: []byte(`{"tool_artifact_sha256":"` + hash + `"}`), Deadline: deadline,
	}}
	receipt, err := router.Start(t.Context(), start)
	if err != nil || receipt.Delivery != contract.Dispatched || receipt.Process == nil {
		t.Fatalf("start: %+v, %v", receipt, err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = driver.Stop(ctx, executor.ProcessRef{RunID: receipt.RunID, AttemptID: receipt.AttemptID,
			OperationID: receipt.OperationID, Handle: receipt.Handle})
	}()

	// Preserve the original control contract while retiring ordinary starts.
	close(withdrawn)
	controller, err := NewProcess(driver, nil)
	if err != nil {
		t.Fatal(err)
	}
	router, err = dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{
		binding: {Control: controller},
	}, nil, func(_ context.Context, call contract.ControlCall) error {
		if call.OperationID != receipt.OperationID || call.Handle != receipt.Handle {
			return errors.New("control does not refer to the original operation")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	control := contract.ControlCall{RequestID: "inspect", RunID: "run", StepKey: "step", AttemptID: "attempt",
		OperationID: "operation", Handle: receipt.Handle, Provider: providerRef, Executor: executorRef,
		BindingDigest: binding.Digest, Action: contract.ActionInspect, Deadline: time.Now().Add(5 * time.Second)}
	before, err := router.Control(t.Context(), control)
	if err != nil || before.Snapshot == nil || before.Snapshot.Reclaimed {
		t.Fatalf("inspect before stop: %+v, %v", before, err)
	}
	control.RequestID, control.Action = "stop", contract.ActionStop
	wrong := control
	wrong.BindingDigest = "current-default"
	bad, err := router.Control(t.Context(), wrong)
	if err == nil || bad.Delivery != contract.NotDispatched {
		t.Fatalf("substituted binding control: %+v, %v", bad, err)
	}
	stopped, err := router.Control(t.Context(), control)
	if err != nil || stopped.Snapshot == nil || !stopped.Snapshot.Reclaimed || !stopped.Snapshot.Exited {
		t.Fatalf("stop through original provider: %+v, %v", stopped, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := receipt.Process.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := receipt.Process.ReleaseOutputs(); err != nil {
		t.Fatal(err)
	}
	receipt.Process.Retire()
	if err := receipt.Process.Wait(ctx); err == nil {
		t.Fatal("retired session still resolves a process")
	}
}

type sleepFixture struct {
	native, hash string
	size         int64
}

func (s sleepFixture) Prepare(context.Context, contract.OperationIntent) (executor.ProcessSpec, error) {
	return executor.ProcessSpec{Executable: s.native, SHA256: s.hash, Arguments: []string{"25"},
		MaxExecutableBytes: s.size, MaxLogBytes: 64}, nil
}

type livePermit struct {
	deadline time.Time
	done     <-chan struct{}
}

func (p livePermit) Deadline() time.Time   { return p.deadline }
func (p livePermit) Done() <-chan struct{} { return p.done }
func (p livePermit) Check(context.Context, contract.StartIdentity) error {
	select {
	case <-p.done:
		return errors.New("start withdrawn")
	default:
		return nil
	}
}
func (p livePermit) Claim(ctx context.Context, identity contract.StartIdentity) error {
	return p.Check(ctx, identity)
}

func TestInvalidStartPreservesRequestIdentity(t *testing.T) {
	for name, starter := range map[string]dispatch.Starter{
		"task": HTTPTask{}, "reset": ResetHTTP{}, "latency": &Toxiproxy{}, "process": &Process{},
	} {
		t.Run(name, func(t *testing.T) {
			c := contract.StartCall{RequestID: "request", Permit: livePermit{deadline: time.Now().Add(time.Minute)},
				Intent: contract.OperationIntent{Action: contract.ActionStart, RunID: "run", AttemptID: "attempt", OperationID: "original", ExternalKey: "original"}}
			before := time.Now()
			r, err := starter.Start(t.Context(), c)
			if err == nil || r.Delivery != contract.NotDispatched || r.Handle != "" || r.Timing != (contract.LaunchTiming{}) ||
				r.ObservedAt.Before(before) || r.ObservedAt.After(time.Now()) || r.RequestID != c.RequestID ||
				r.RunID != c.Intent.RunID || r.AttemptID != c.Intent.AttemptID || r.OperationID != c.Intent.OperationID {
				t.Fatalf("invalid payload receipt=%+v err=%v", r, err)
			}
		})
	}
}

func TestProcessControlRefusalTime(t *testing.T) {
	// Expose only the required interface. A rejected cooperative stop must
	// neither fall through to a forced stop nor claim the process exited.
	p, err := NewProcess(struct{ ProcessExecutor }{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []contract.Action{contract.ActionStop, contract.ActionStart} {
		c := contract.ControlCall{Action: action, RequestID: "request", RunID: "run", AttemptID: "attempt",
			OperationID: "original", Handle: "process", NormalStop: action == contract.ActionStop}
		before := time.Now()
		got, err := p.Control(t.Context(), c)
		if err == nil || got.Delivery != contract.NotDispatched || got.Snapshot != nil ||
			got.ObservedAt.Before(before) || got.ObservedAt.After(time.Now()) ||
			got.RequestID != c.RequestID || got.Action != action || got.RunID != c.RunID ||
			got.AttemptID != c.AttemptID || got.OperationID != c.OperationID {
			t.Errorf("control refusal=%+v err=%v", got, err)
		}
	}
}
