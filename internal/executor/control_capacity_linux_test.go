package executor

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Saturating one lane must not silently grant another lane or change the
// action. No OS processes, network connections or real timeouts are needed.
func TestInspectionCapacity(t *testing.T) {
	for _, engine := range []string{"process", "proxy"} {
		t.Run(engine, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				normal, reserved := make(chan struct{}, 1), make(chan struct{}, 1)
				ref := ProcessRef{RunID: "r", AttemptID: "a", OperationID: "op", Handle: "h"}
				local := &LocalProcesses{inspectSlots: normal, stopSlots: reserved, items: map[string]*localProcess{"h": {preparedProcess: &preparedProcess{}, ref: ref, snapshot: ProcessSnapshot{Ref: ref}}}}
				proxy := &ProxyHTTP{inspect: normal, stop: reserved}
				inspect := func(call contract.ControlCall) error {
					if engine == "process" {
						result, delivery, err := local.Control(t.Context(), call)
						if err == nil && (result.Ref != ref || delivery != contract.Dispatched || result.Exited) {
							t.Fatal("wrong process observation")
						}
						return err
					}
					present, _, err := proxy.Control(t.Context(), call, "", func(ProxyRead) (bool, error) { return true, nil })
					if err == nil && !present {
						t.Fatal("missing original rule")
					}
					return err
				}
				check := func(cleanup bool, want error) {
					t.Helper()
					c := contract.ControlCall{RunID: ref.RunID, AttemptID: ref.AttemptID, OperationID: ref.OperationID, Handle: ref.Handle, Action: contract.ActionInspect, Deadline: time.Now().Add(time.Second)}
					if cleanup {
						c.CleanupDeadline = c.Deadline
					}
					if err := inspect(c); !errors.Is(err, want) {
						t.Fatalf("cleanup=%t got %v want %v", cleanup, err, want)
					}
				}
				normal <- struct{}{}
				check(false, context.DeadlineExceeded)
				check(true, nil)
				<-normal
				reserved <- struct{}{}
				check(false, nil)
				check(true, context.DeadlineExceeded)
				<-reserved
				check(true, nil)
				if len(normal)+len(reserved) != 0 {
					t.Fatal("control capacity leaked")
				}
			})
		})
	}
}
