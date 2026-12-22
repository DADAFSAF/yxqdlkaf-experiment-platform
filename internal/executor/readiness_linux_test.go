package executor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestInspectReadinessOutput(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "handle"}
	proc := &localProcess{preparedProcess: &preparedProcess{work: work, readinessOutput: "capture.flow"}, ref: ref, snapshot: ProcessSnapshot{Ref: ref}}
	local := LocalProcesses{items: map[string]*localProcess{ref.Handle: proc}}
	check := func(want bool) {
		t.Helper()
		got, err := local.Inspect(ref)
		if err != nil || got.OutputPresent != want {
			t.Fatalf("want %v, got %+v %v", want, got, err)
		}
	}
	check(false)
	path := filepath.Join(work, "outputs", "capture.flow")
	if err := os.Symlink("other", path); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	proc.snapshot.Exited = true
	check(false)
}

func TestCooperativeStopMarker(t *testing.T) {
	work := t.TempDir()
	ref := ProcessRef{RunID: "a", AttemptID: "b", OperationID: "c", Handle: "h"}
	proc := &localProcess{preparedProcess: &preparedProcess{work: work}, ref: ref, snapshot: ProcessSnapshot{Ref: ref}}
	local := LocalProcesses{stopSlots: make(chan struct{}, 1), items: map[string]*localProcess{ref.Handle: proc}}
	if _, _, err := local.RequestFinish(t.Context(), ref); err == nil {
		t.Fatal("undeclared stop")
	}
	proc.stopFile = "finish.request"
	other := ref
	other.OperationID = "different"
	if _, _, err := local.RequestFinish(t.Context(), other); err == nil {
		t.Fatal("wrong operation")
	}
	state, d, err := local.RequestFinish(t.Context(), ref)
	if err != nil || d != contract.Dispatched || state.Reaped || state.Exited {
		t.Fatalf("unexpected acknowledgement: %+v %v", state, err)
	}
	if _, err := os.Stat(filepath.Join(work, proc.stopFile)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := local.RequestFinish(t.Context(), ref); err == nil {
		t.Fatal("duplicate stop")
	}
}
