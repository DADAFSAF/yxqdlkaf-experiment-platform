package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const datasetFixture = "{\"id\":\"version-7\"}\n"

type scriptLedger struct {
	artifact.Index
	artifact.LifecycleIndex
	files map[string]artifact.LifecycleRecord
	reads []artifact.BoundUse
}

func (l *scriptLedger) DatasetInput(_ context.Context, use artifact.BoundUse, source string) (contract.Ref, error) {
	if source != "source" || use.Slot != "dataset" || use.Ref.Valid() {
		return contract.Ref{}, artifact.ErrUnavailable
	}
	return l.files["dataset"].Ref, nil
}

func (l *scriptLedger) FindBoundUse(_ context.Context, use artifact.BoundUse) (artifact.LifecycleRecord, error) {
	l.reads = append(l.reads, use)
	file, ok := l.files[use.Slot]
	if !ok || use.RunID != "run" || use.AttemptID != "attempt" || use.OperationID != "start" || use.StepKey != "consumer" || use.Ref != file.Ref || use.Kind != file.Kind {
		return artifact.LifecycleRecord{}, artifact.ErrUnavailable
	}
	return file, nil
}

func scriptFiles(t *testing.T) (*artifact.Lifecycle, *scriptLedger) {
	t.Helper()
	local, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	index := &scriptLedger{files: map[string]artifact.LifecycleRecord{}}
	for slot, content := range map[string]string{"sample": "fixed-sample", "dataset": datasetFixture} {
		body, err := local.Publish(t.Context(), strings.NewReader(content), 1024, nil)
		if err != nil {
			t.Fatal(err)
		}
		kind := capability.ComparisonInputRef
		if slot == "sample" {
			kind = contract.Ref{ID: "load-dataset", Version: "v1"}
		}
		index.files[slot] = artifact.LifecycleRecord{State: artifact.Available, Record: artifact.Record{
			Ref: contract.Ref{ID: slot, Version: "7"}, Kind: kind, Body: body}}
	}
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	store, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	return store, index
}

func scriptOperation(t *testing.T, script []byte, env string, input any) contract.OperationIntent {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := json.Marshal(map[string]string{"environment_sha256": env, "tool_artifact_sha256": strings.Repeat("a", 64), "support_artifact_sha256": k6Digest(script), "contract_digest": "digest"})
	if err != nil {
		t.Fatal(err)
	}
	return contract.OperationIntent{RunID: "run", StepKey: "consumer", AttemptID: "attempt", OperationID: "start", Action: contract.ActionStart,
		BindingDigest: "digest", Payload: payload, Binding: binding, RecordedAt: time.Now(), Deadline: time.Now().Add(time.Minute)}
}

func stageScriptFiles(t *testing.T, spec executor.ProcessSpec) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range spec.SupportFiles {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range spec.InputFiles {
		r, err := f.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err = errors.Join(err, r.Close()); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, f.Name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestProjectScriptDataset(t *testing.T) {
	store, index := scriptFiles(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "lib", "python3.12"), 0700); err != nil {
		t.Fatal(err)
	}
	env, err := python.EnvironmentDigest(t.Context(), root, root)
	if err != nil {
		t.Fatal(err)
	}
	script := []byte(`import json, sys
value = "base"
if len(sys.argv) == 6:
    with open(sys.argv[5], "rb") as src:
        raw = src.read()
    sys.stdout.buffer.write(raw)
    value = "converted-" + json.loads(raw)["id"]
with open(sys.argv[3], "w") as dst:
    print(json.dumps({sys.argv[2]: value}), file=dst)
with open(sys.argv[4], "w") as receipt:
    json.dump({"reported_rows": 1}, receipt)
`)
	strategy := GeneratorStrategy{Script: script, Python: ComparisonStrategy{Python: filepath.Join(root, "python"), PythonHome: root, PackageDirectory: root, Artifacts: store, Uses: index}}
	for _, source := range []string{"", "source"} {
		index.reads = nil
		intent := capability.GeneratorIntent{Rows: 1, KeyField: "newKey", DatasetStep: source}
		op := scriptOperation(t, script, env, intent)
		spec, err := strategy.Prepare(t.Context(), op)
		if err != nil {
			t.Fatal(err)
		}
		if len(index.reads) != 0 {
			t.Fatal("file opened before staging")
		}
		dir := stageScriptFiles(t, spec)
		want := ""
		if source != "" {
			want = datasetFixture
			if len(index.reads) != 1 || index.reads[0].Ref.Version != "7" || len(spec.Arguments) != 9 {
				t.Fatal("dataset not bound")
			}
		} else if len(index.reads) != 0 || len(spec.Arguments) != 8 {
			t.Fatal("changed legacy script arguments")
		}
		t.Run("python-"+source, func(t *testing.T) {
			exe := os.Getenv("PG_V3_TEST_PYTHON")
			if exe == "" {
				t.Skip("set PG_V3_TEST_PYTHON to exercise the Python entry")
			}
			if err := os.Mkdir(filepath.Join(dir, "outputs"), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), exe, spec.Arguments...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
				t.Fatalf("python script: %q %v", out, err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "outputs", generatedDataset))
			if err != nil {
				t.Fatal(err)
			}
			coverage, err := verifiedDataset(t.Context(), data, intent, 1)
			key := "base"
			if source != "" {
				key = "converted-version-7"
			}
			if err != nil || coverage.Verified != 1 || len(coverage.Keys) != 1 || coverage.Keys[0] != key {
				t.Fatalf("unexpected conversion: %+v %v", coverage, err)
			}
		})
	}
}

func TestK6DatasetArguments(t *testing.T) {
	store, index := scriptFiles(t)
	script := []byte("export default function exercise(sample,send,data){process.stdout.write([arguments.length,sample,data].join('|'))}")
	sample := index.files["sample"]
	for _, source := range []string{"", "source"} {
		index.reads = nil
		op := scriptOperation(t, script, "", capability.HTTPLoadIntent{
			Source: contract.Ref{ID: "metrics", Version: "v1"}, ToolVersion: "v1.0.0", Method: "POST", Endpoint: "https://fixture.invalid/test",
			DatasetStep: source, Sample: sample.Ref, SampleSHA256: sample.Body.SHA256, Curve: "constant-arrival-rate", Metric: "endpoint_request_starts",
			Controls: capability.LoadControls{IterationsPerSecond: 1, DurationSeconds: 5, MaxVUs: 1, WindowMS: 1000, StableMS: 1000, MaxAgeMS: 2000, MinStartsPerSecond: 1, StopErrorBPS: 100}})
		op.Provider = contract.Ref{ID: capability.K6Implementation, Version: "v1"}
		op.Executor = contract.Ref{ID: capability.NativeExecutor, Version: "v1"}
		strategy, _, err := NewK6Strategy(op, K6Assets{Executable: filepath.Join(t.TempDir(), "k6"), Version: "v1.0.0", Script: script, Artifacts: store, Uses: index, MaxSampleBytes: 1024, MaxExecutableBytes: 1024, MaxLogBytes: 1024})
		if err != nil {
			t.Fatal(err)
		}
		spec, err := strategy.Prepare(t.Context(), op)
		if err != nil {
			t.Fatal(err)
		}
		if len(index.reads) != 0 {
			t.Fatal("file opened before staging")
		}
		dir := stageScriptFiles(t, spec)
		want := "2|fixed-sample|"
		if source != "" {
			want = "3|fixed-sample|" + datasetFixture
			if len(index.reads) != 2 || index.reads[1].Ref != (contract.Ref{ID: "dataset", Version: "7"}) {
				t.Fatalf("unbound dataset %+v", index.reads)
			}
		} else if len(index.reads) != 1 {
			t.Fatal("changed legacy sample binding")
		}
		// Run the real entry and workload with local stand-ins for k6 builtins.
		t.Run("node-"+source, func(t *testing.T) {
			node, err := exec.LookPath("node")
			if err != nil {
				t.Skip("node is required for the offline k6 entry test")
			}
			entry := strings.ReplaceAll(string(spec.SupportFiles["entry.js"]), "import http from 'k6/http';", "const http = {};")
			entry = strings.ReplaceAll(entry, "import { Counter, Trend } from 'k6/metrics';", "class Counter{add(){}};const Trend=Counter;")
			entry = strings.ReplaceAll(entry, "export default function ()", "function iteration()")
			src := "import fs from 'node:fs'; const __ENV=process.env; const open=p=>fs.readFileSync(p,'utf8');\n" + entry + "\niteration()"
			cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", src)
			cmd.Dir = dir
			cmd.Env = spec.Environment
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
				t.Fatalf("k6 entry fixture: %q %v", out, err)
			}
		})
	}
}

func TestScriptDatasetUnavailable(t *testing.T) {
	store, index := scriptFiles(t)
	op := scriptOperation(t, nil, "", nil)
	input := scriptDataset(op, "source", store, index)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := input.Open(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := scriptDataset(op, "other", store, index).Open(t.Context()); !errors.Is(err, artifact.ErrUnavailable) {
		t.Fatal(err)
	}
	delete(index.files, "dataset")
	if _, err := input.Open(t.Context()); !errors.Is(err, artifact.ErrUnavailable) {
		t.Fatal(err)
	}
	if len(index.reads) > 0 {
		t.Fatal("fallback to another version")
	}
}
