package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type stopManifest string

func (m stopManifest) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(fmt.Sprintf(`{"reason":%q,"count":1,"size_bytes":20}`, string(m)))), nil
}

func TestCaptureStopReason(t *testing.T) {
	for _, reason := range []string{"duration_limit", "size_limit", "stop_after", "forced"} {
		for _, planned := range []bool{true, false} {
			c := RecordingCollector{Executor: stopManifest(reason)}
			_, err := c.readStatus(t.Context(), executor.ProcessRef{}, 40, planned)
			valid := planned && reason == "stop_after" || !planned && (reason == "duration_limit" || reason == "size_limit")
			if valid && err != nil || !valid && !errors.Is(err, ErrInvalidCaptureOutput) {
				t.Fatalf("%s planned=%t err=%v", reason, planned, err)
			}
		}
	}
}
func TestRecorderCooperativeStopIsOptIn(t *testing.T) {
	_, digest, err := mitmdump.Recorder()
	if err != nil {
		t.Fatal(err)
	}
	strategy := RecordingStrategy{ListenAddress: netip.MustParseAddrPort("127.0.0.1:18089")}
	op := contract.OperationIntent{StepKey: "capture", SlotGroup: &contract.SlotGroup{Leader: "capture"},
		Binding: []byte(fmt.Sprintf(`{"readiness":"capture_open_v1","tool_artifact_sha256":"tool","support_artifact_sha256":%q}`, digest)),
		Payload: []byte(`{"endpoint":"http://localhost/sample","duration_seconds":30,"max_bytes":1000}`)}
	for _, planned := range []bool{false, true} {
		op.SlotGroup.CooperativeStop = planned
		spec, err := strategy.Prepare(t.Context(), op)
		if err != nil || (spec.StopFile == "finish.request") != planned || slices.Contains(spec.Environment, "PG_CAPTURE_FINISH=1") != planned {
			t.Fatalf("planned=%t spec=%v err=%v", planned, spec.StopFile, err)
		}
	}
}
