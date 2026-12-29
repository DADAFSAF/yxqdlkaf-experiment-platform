package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Exercise the unmodified entry, metrics pipe and summary parser with real k6.
// The ledger and process staging are local fixtures, not a Linux deployment.
func TestK6DatasetLoopback(t *testing.T) {
	binary := os.Getenv("PG_V3_TEST_K6")
	if binary == "" {
		t.Skip("requires PG_V3_TEST_K6 pointing to isolated k6 v1.0.0")
	}
	var hits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 256))
		if err != nil || r.Method != "POST" || r.URL.Path != "/dataset" || string(body) != "fixed-sample|version-7" {
			t.Error("unexpected request from dataset workload")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	store, index := scriptFiles(t)
	sample := index.files["sample"]
	script := []byte(`export default function(sample, send, data) {
  send(sample + "|" + JSON.parse(data.trim()).id);
}`)
	op := scriptOperation(t, script, "", capability.HTTPLoadIntent{
		Source: contract.Ref{ID: "metrics", Version: "v1"}, ToolVersion: "v1.0.0", Method: "POST", Endpoint: target.URL + "/dataset",
		DatasetStep: "source", Sample: sample.Ref, SampleSHA256: sample.Body.SHA256, Curve: "constant-arrival-rate", Metric: "endpoint_request_starts",
		Controls: capability.LoadControls{IterationsPerSecond: 1, DurationSeconds: 5, MaxVUs: 1, WindowMS: 1000, StableMS: 1000, MaxAgeMS: 2000, MinStartsPerSecond: 1, StopErrorBPS: 100}})
	op.Provider = contract.Ref{ID: capability.K6Implementation, Version: "v1"}
	op.Executor = contract.Ref{ID: capability.NativeExecutor, Version: "v1"}
	strategy, stream, err := NewK6Strategy(op, K6Assets{Executable: binary, Version: "v1.0.0", Script: script, Artifacts: store, Uses: index, MaxSampleBytes: 1024, MaxExecutableBytes: 256 << 20, MaxLogBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	spec, err := strategy.Prepare(t.Context(), op)
	if err != nil {
		t.Fatal(err)
	}
	dir := stageScriptFiles(t, spec)
	if err := os.Mkdir(filepath.Join(dir, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.Executable, spec.Arguments...)
	var stderr bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, spec.Environment, spec.Metrics, &stderr
	if err := errors.Join(cmd.Run(), spec.Metrics.Close()); err != nil {
		t.Fatalf("k6: %v %s", err, stderr.String())
	}
	if len(stream.Windows()) == 0 {
		t.Fatal("no closed observation window")
	}
	file, err := os.Open(filepath.Join(dir, "outputs", "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	summary, err := ReadK6Summary(file, op)
	if err = errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	if hits.Load() == 0 || summary.Starts == nil || *summary.Starts != hits.Load() {
		t.Fatalf("receiver count %d disagrees with summary %+v", hits.Load(), summary)
	}
	t.Logf("verified %d requests, %d closed windows, operation %s", hits.Load(), len(stream.Windows()), summary.OperationID)
}
