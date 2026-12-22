package provider

import (
	"context"
	"testing"

	harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestHarnessCancelReceiptAndQueryKeepOriginalIdentity(t *testing.T) {
	call := contract.ControlCall{Handle: "original", Action: contract.ActionStop}
	channel := harnessControlFixture{task: harness.Task{RunID: call.Handle, Status: "cancelled"}}
	provider := Harness{Executor: &channel}
	stop, err := provider.Control(t.Context(), call)
	if err != nil || stop.Snapshot == nil || stop.Snapshot.Reclaimed || stop.Snapshot.Exited {
		t.Fatalf("cancel response asserted termination: %+v, %v", stop, err)
	}
	call.Action = contract.ActionInspect
	channel.task.RunID = "different"
	snapshot, err := provider.Control(t.Context(), call)
	if err == nil || snapshot.Snapshot != nil || snapshot.Delivery != contract.DispatchUnknown {
		t.Fatalf("substituted task response accepted: %+v, %v", snapshot, err)
	}
	channel.task = harness.Task{RunID: call.Handle, Status: "needs_reconciliation"}
	snapshot, err = provider.Control(t.Context(), call)
	if err != nil || snapshot.Snapshot == nil || snapshot.Snapshot.Reclaimed {
		t.Fatalf("reconciliation state appeared terminal: %+v, %v", snapshot, err)
	}
	channel.task.Status = "cancelled"
	snapshot, err = provider.Control(t.Context(), call)
	if err != nil || snapshot.Snapshot == nil || !snapshot.Snapshot.Reclaimed {
		t.Fatalf("verified terminal query was not recognized: %+v, %v", snapshot, err)
	}
}

func TestHarnessTerminalResultRetainsKnownZeroAndUnconfirmedEffects(t *testing.T) {
	channel := harnessControlFixture{task: harness.Task{RunID: "original", Status: "cancelled", Result: []byte(`{
		"queue_wait_ms": 0, "real_model_calls": 0, "mcp_calls": -2, "execution_ms": "4",
		"worker_exit_confirmed": true, "remote_execution_state": "unconfirmed", "domain_result": {"raw": "hidden"}
	}`)}}
	provider := Harness{Executor: &channel}
	outcome, err := provider.Control(t.Context(), contract.ControlCall{Handle: "original", Action: contract.ActionInspect})
	if err != nil || outcome.Snapshot == nil || !outcome.Snapshot.Exited || !outcome.Snapshot.CleanupPending || outcome.Snapshot.Reclaimed {
		t.Fatalf("Harness terminal status replaced missing cleanup proof: %+v, %v", outcome, err)
	}
	facts := outcome.Snapshot.RemoteFacts
	if facts == nil || facts.QueueWaitMS == nil || *facts.QueueWaitMS != 0 || facts.ModelCalls == nil || *facts.ModelCalls != 0 ||
		facts.MCPCalls != nil || facts.ExecutionMS != nil || facts.WorkerExitConfirmed == nil || !*facts.WorkerExitConfirmed {
		t.Fatalf("unreliable metrics replaced verified facts: %+v", facts)
	}
}

type harnessControlFixture struct {
	HarnessExecution
	task harness.Task
}

func TestHarnessExitEvidenceRequiresBooleanWhenPresent(t *testing.T) {
	call := contract.ControlCall{Handle: "original", Action: contract.ActionInspect}
	channel := harnessControlFixture{task: harness.Task{RunID: call.Handle, Status: "cancelled"}}
	p := Harness{Executor: &channel}
	for _, tc := range []struct {
		result  string
		pending bool
	}{
		{`{"worker_exit_confirmed":"false","remote_execution_state":"confirmed"}`, true},
		{`{"worker_exit_confirmed":null}`, true},
		{`{"worker_exit_confirmed":1}`, true},
		{"", false},
		{`null`, true},
		{`[]`, true},
		{`{"worker_exit_confirmed":false}`, true},
		{`{"worker_exit_confirmed":false,"worker_exit_confirmed":true}`, true},
		{`{"remote_execution_state":"unconfirmed","remote_execution_\u0073tate":"confirmed"}`, true},
		{`{"Worker_Exit_Confirmed":false}`, true},
		{`{"remote_execution_state":"confirmed","REMOTE_EXECUTION_STATE":"unconfirmed"}`, true},
		{`{"worker_exit_confirmed":true,"remote_execution_state":"unconfirmed"}`, true},
		{`{"worker_exit_confirmed":true,"remote_execution_state":"confirmed"}`, false},
		{`{"real_model_calls":0}`, false},
	} {
		channel.task.Result = []byte(tc.result)
		got, err := p.Control(t.Context(), call)
		s := got.Snapshot
		if err != nil || s == nil || !s.Exited || s.Reclaimed == tc.pending || s.CleanupPending != tc.pending {
			t.Errorf("wrong cleanup decision for %s: %+v, %v", tc.result, s, err)
		}
	}
}

func (f *harnessControlFixture) Get(context.Context, string) (harness.Task, error) {
	return f.task, nil
}

func (f *harnessControlFixture) Cancel(context.Context, string) (harness.Task, error) {
	return f.task, nil
}

func TestRecordEvidenceChecksOriginalSourceAndFormat(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "items/1", Field: "items", SourceField: "owner", Required: []string{"first"}}
	for _, tc := range []struct{ business, status string }{
		{`{"owner":"other","items":["first"]}`, "source_mismatch"},
		{`{"owner":"other","owner":"original","items":["first"]}`, "invalid_format"},
		{`{"owner":"original","items":[],"items":["first"]}`, "invalid_format"},
		{`{"owner":"original","items":[null]}`, "invalid_format"},
		{`{"owner":"original","items":[]}`, "available"},
		{`{"owner":"original"}`, "missing_output"},
	} {
		raw := []byte(`{"domain_result":{"schema_version":"items/1","business":` + tc.business + `}}`)
		got := projectRecordEvidence(uniqueObjectFields(raw), "original", rule)
		if got.Status != tc.status {
			t.Fatalf("got %+v, expected %s", got, tc.status)
		}
	}
}

func TestHarnessTraceIsBoundToOriginalTerminalQuery(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	channel := harnessControlFixture{task: harness.Task{RunID: "original", Status: "succeeded", Trace: []byte(`{"trace_id":"` + id + `","other":"private"}`)}}
	h := Harness{Executor: &channel}
	call := contract.ControlCall{Handle: "original", Action: contract.ActionInspect}
	reply, err := h.Control(t.Context(), call)
	if err != nil || reply.Snapshot == nil || reply.Snapshot.RemoteFacts == nil || *reply.Snapshot.RemoteFacts != (contract.RemoteFacts{TraceID: id}) {
		t.Fatalf("trace-only response: %+v %v", reply, err)
	}
	for _, raw := range []string{`{"trace_id":"00000000000000000000000000000000"}`, `{"trace_id":"` + id + `","trace_id":null}`, `{"trace_id":"` + id + `","Trace_ID":null}`, `{"trace_id":"ABCDEF0123456789abcdef0123456789"}`, `{"trace_id":"bad"}`, `{"trace_id":123}`} {
		channel.task.Trace = []byte(raw)
		channel.task.Result = []byte(`{"execution_ms":7}`)
		reply, err = h.Control(t.Context(), call)
		if err != nil || reply.Snapshot == nil || reply.Snapshot.RemoteFacts == nil || reply.Snapshot.RemoteFacts.TraceID != "" || reply.Snapshot.RemoteFacts.ExecutionMS == nil || *reply.Snapshot.RemoteFacts.ExecutionMS != 7 {
			t.Errorf("invalid trace affected facts: %s", raw)
		}
	}
}
