package runtime

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestConfirmedStartFailureRecovery(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{contract.ErrCredentialUnavailable, "credential_unavailable"},
		{contract.ErrToolUnavailable, "tool_unavailable"},
		{contract.ErrNamespaceUnavailable, "namespace_unavailable"},
		{contract.ErrImageUnavailable, "image_unavailable"},
		{contract.ErrToolMismatch, "tool_mismatch"},
		{contract.ErrEngineUnavailable, "engine_unavailable"},
		{errors.Join(context.DeadlineExceeded, contract.ErrEngineUnavailable), "deadline_exceeded"},
		{errors.Join(context.Canceled, contract.ErrToolUnavailable), "canceled"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			code := resultErrorCode(fmt.Errorf("private detail: %w", tc.err))
			if code != tc.code {
				t.Fatalf("unexpected public error %q", code)
			}
			a := contract.RecoveryAttempt{StartRecorded: true, NotDispatched: true, StartErrorCode: code}
			c := persistence.TrafficCompletion{FailureCode: "recovery_not_dispatched"}
			var r TrafficRecovery
			if err := r.recoverAttempt(t.Context(), a, &c); err != nil || c.FailureCode != tc.code {
				t.Fatalf("lost cause after restart: %q, %v", c.FailureCode, err)
			}
			a.NotDispatched = false
			if err := r.recoverAttempt(t.Context(), a, &c); err == nil {
				t.Fatal("error code alone cannot establish non-delivery")
			}
		})
	}
	if got := notDispatchedCode("/private/file", "step_not_dispatched"); got != "step_not_dispatched" {
		t.Fatal("leaked raw cause")
	}
}

func TestRecoveredMissingImageNeedsOriginalHandle(t *testing.T) {
	a := contract.RecoveryAttempt{Executor: contract.Ref{ID: capability.NativeExecutor, Version: "v1"}, OperationID: "op", Handle: "job", StartRecorded: true, Reclaimed: true, ToolFailure: contract.MissingImage}
	var released int
	r := TrafficRecovery{ReleaseOriginal: func(original contract.RecoveryAttempt) error {
		released++
		if original.Handle != "job" || original.OperationID != "op" {
			t.Fatal("released different operation")
		}
		return nil
	}}
	var result persistence.TrafficCompletion
	if err := recoverMeasuredLoad(r, t.Context(), a, planner.ExecutionStep{}, &result, false); err != nil || released != 1 || result.FailureCode != "image_unavailable" {
		t.Fatalf("lost confirmed image failure %q: %v", result.FailureCode, err)
	}
	a.IdentityConflict = true
	if err := recoverMeasuredLoad(r, t.Context(), a, planner.ExecutionStep{}, &result, false); err == nil || released != 1 {
		t.Fatal("released without verified identity")
	}
}

func TestRecoveredToolFailureNeedsConfirmedReceipt(t *testing.T) {
	for _, tc := range []struct {
		failure contract.ToolFailure
		want    string
	}{
		{contract.MissingDependency, "tool_dependency_unavailable"},
		{contract.ScriptException, "script_exception"},
		{"/private/detail", ""},
	} {
		s := &contract.OperationSnapshot{ToolFailure: tc.failure, Exited: true, Reclaimed: true}
		reply := contract.ControlReceipt{Snapshot: s}
		if code := controlFact(contract.ExecutionCall{}, reply, nil).ErrorCode; code != tc.want {
			t.Fatalf("unexpected code %q", code)
		}
		s.Reclaimed = false
		if code := controlFact(contract.ExecutionCall{}, reply, nil).ErrorCode; code != "" {
			t.Fatalf("published unconfirmed cause %q", code)
		}
		if tc.want == "" {
			continue
		}
		a := contract.RecoveryAttempt{Executor: contract.Ref{ID: capability.NativeExecutor, Version: "v1"}, OperationID: "op", Handle: "original", StartRecorded: true, Reclaimed: true, ToolFailure: tc.failure}
		var released int
		r := TrafficRecovery{ReleaseOriginal: func(contract.RecoveryAttempt) error { released++; return nil }}
		var c persistence.TrafficCompletion
		if err := recoverMeasuredLoad(r, t.Context(), a, planner.ExecutionStep{}, &c, false); err != nil || released != 1 || c.FailureCode != tc.want {
			t.Fatalf("lost failure %q, released %d, err %v", c.FailureCode, released, err)
		}
		a.IdentityConflict = true
		if err := recoverMeasuredLoad(r, t.Context(), a, planner.ExecutionStep{}, &c, false); err == nil || released != 1 {
			t.Fatal("released without original operation identity")
		}
	}
}
