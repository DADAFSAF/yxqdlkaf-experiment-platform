package runtime

import (
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestProxyRemovalRequiresOrderedProof(t *testing.T) {
	start := contract.ExecutionCall{RequestID: "create", Action: contract.ActionStart}
	stop := contract.ExecutionCall{RequestID: "delete", Action: contract.ActionStop, Handle: "original"}
	read := contract.ExecutionCall{RequestID: "verify", Action: contract.ActionInspect, Handle: "original"}
	check := read
	check.Deadline = time.Now().Add(time.Second)
	check.CleanupDeadline = check.Deadline
	read.Deadline, read.CleanupDeadline = check.Deadline.UTC(), check.CleanupDeadline.UTC()
	launch := persistence.ProxyEvent{Call: &start}
	ack := persistence.ProxyEvent{Fact: &contract.ReceiptFact{Call: start, Delivery: contract.Dispatched, StartHandle: "original"}}
	accepted := persistence.ProxyEvent{Fact: &contract.ReceiptFact{Call: stop, Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyDeleteAccepted}}}
	observed := time.Now()
	matched := persistence.ProxyEvent{Fact: &contract.ReceiptFact{Call: stop, Delivery: contract.DispatchUnknown, ErrorCode: "deadline_exceeded", Snapshot: &contract.OperationSnapshot{ProxyRuleMatchedAt: &observed}}}
	inspect := persistence.ProxyEvent{Call: &read}
	absent := persistence.ProxyEvent{Fact: &contract.ReceiptFact{Call: read, Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRuleAbsent}}}
	del := persistence.ProxyEvent{Call: &stop}
	earlier := read
	earlier.RequestID = "earlier"
	oldCall := persistence.ProxyEvent{Call: &earlier}
	oldReply := persistence.ProxyEvent{Fact: &contract.ReceiptFact{Call: earlier, Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRuleAbsent}}}
	foreignStart := start
	foreignStart.OperationID = "other"
	foreignAck := *ack.Fact
	foreignAck.Call = foreignStart
	foreignRead := *absent.Fact
	foreignRead.Call.BindingDigest = "other"
	for _, tc := range []struct {
		name, want string
		events     []persistence.ProxyEvent
	}{
		{"unknown", "", []persistence.ProxyEvent{launch, inspect, absent}},
		{"foreign creation", "", []persistence.ProxyEvent{{Call: &foreignStart}, {Fact: &foreignAck}, inspect, absent}},
		{"wrong read binding", "", []persistence.ProxyEvent{launch, ack, inspect, {Fact: &foreignRead}}},
		{"match without issued stop", "", []persistence.ProxyEvent{launch, matched, inspect, absent}},
		{"accepted alone", "", []persistence.ProxyEvent{launch, del, accepted, inspect, absent}},
		{"no read", "", []persistence.ProxyEvent{launch, ack, del, accepted}},
		{"late read reply", "", []persistence.ProxyEvent{launch, inspect, ack, absent}},
		{"late older read cannot replace uncommitted second read", "", []persistence.ProxyEvent{launch, ack, oldCall, inspect, oldReply}},
		{"second read confirmed despite older reply", "create", []persistence.ProxyEvent{launch, ack, oldCall, inspect, absent, oldReply}},
		{"late create", "", []persistence.ProxyEvent{launch, inspect, absent, ack}},
		{"new positive", "", []persistence.ProxyEvent{launch, ack, del, inspect, absent, matched}},
		{"duplicate launch", "", []persistence.ProxyEvent{launch, ack, launch, inspect, absent}},
		{"fresh absence", "create", []persistence.ProxyEvent{launch, ack, del, accepted, inspect, absent}},
		{"lost delete reply", "delete", []persistence.ProxyEvent{launch, del, matched, inspect, absent}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := orderedRemoval(tc.events, check)
			if got != tc.want || tc.want == "" && !errors.Is(err, ErrProxyRemovalPending) || tc.want != "" && err != nil {
				t.Fatalf("proof %q, err %v", got, err)
			}
		})
	}
}
