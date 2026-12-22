package dispatch

import (
	"context"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type recoveredFixture struct {
	Controller
	released, cleaned []string
}

func (f *recoveredFixture) ReleaseRecovered(a contract.RecoveryAttempt) error {
	f.released = append(f.released, a.Handle)
	return nil
}
func (f *recoveredFixture) CleanRecovered(a contract.RecoveryAttempt) error {
	f.cleaned = append(f.cleaned, a.Handle)
	return nil
}

func TestRecoverOnlyThroughRetainedBinding(t *testing.T) {
	f := &recoveredFixture{}
	key := Binding{Provider: contract.Ref{ID: "record", Version: "v1"}, Executor: contract.Ref{ID: "native", Version: "v1"}, Digest: "original"}
	d, err := New(map[Binding]ProviderBinding{key: {Control: f}}, nil, func(context.Context, contract.ControlCall) error { t.Fatal("unexpected command"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	a := contract.RecoveryAttempt{Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", Handle: "handle", StartRecorded: true, Reclaimed: true}
	for _, alter := range []func(*contract.RecoveryAttempt){
		func(a *contract.RecoveryAttempt) { a.BindingDigest = "latest" },
		func(a *contract.RecoveryAttempt) { a.Provider.Version = "v2" },
		func(a *contract.RecoveryAttempt) { a.Executor.ID = "other" },
		func(a *contract.RecoveryAttempt) { a.Handle = "" },
		func(a *contract.RecoveryAttempt) { a.Reclaimed = false },
		func(a *contract.RecoveryAttempt) { a.NotDispatched = true },
		func(a *contract.RecoveryAttempt) { a.IdentityConflict = true },
	} {
		wrong := a
		alter(&wrong)
		if d.ReleaseRecovered(wrong) == nil || d.CleanRecovered(wrong) == nil {
			t.Fatalf("accepted invalid recovery: %+v", wrong)
		}
	}
	if err := d.ReleaseRecovered(a); err != nil {
		t.Fatal(err)
	}
	if err := d.CleanRecovered(a); err != nil {
		t.Fatal(err)
	}
	if len(f.released) != 1 || len(f.cleaned) != 1 || f.released[0] != a.Handle || f.cleaned[0] != a.Handle {
		t.Fatalf("wrong operations %+v", f)
	}
}
