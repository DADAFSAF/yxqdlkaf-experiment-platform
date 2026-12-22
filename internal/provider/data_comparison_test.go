package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python"
	"strings"
	"testing"

	duckdbtool "github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/duckdb"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type comparisonUses struct {
	artifact.Index
	artifact.LifecycleIndex
	seen []artifact.BoundUse
}

func (u *comparisonUses) FindBoundUse(_ context.Context, use artifact.BoundUse) (artifact.LifecycleRecord, error) {
	u.seen = append(u.seen, use)
	return artifact.LifecycleRecord{}, artifact.ErrUnavailable
}

func TestComparisonStrategyUsesBothOriginalFileVersions(t *testing.T) {
	root := t.TempDir()
	body, err := artifact.OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	index := &comparisonUses{}
	pub, err := artifact.NewPublisher(body, index)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	s := ComparisonStrategy{Python: filepath.Join(root, "python"), PythonHome: root, PackageDirectory: root,
		MaxExecutableBytes: 1024, MaxLogBytes: 1024, Artifacts: lifecycle, Uses: index}
	if err := os.MkdirAll(filepath.Join(root, "lib", "python3.12"), 0700); err != nil {
		t.Fatal(err)
	}
	env, err := python.EnvironmentDigest(t.Context(), root, root)
	if err != nil {
		t.Fatal(err)
	}
	_, digest := duckdbtool.Adapter()
	op := contract.OperationIntent{RunID: "run", StepKey: "compare", AttemptID: "att", OperationID: "op",
		Payload: json.RawMessage(`{"left":{"id":"a","version":"1"},"right":{"id":"b","version":"3"},"mapping":{"keys":[{"left":"id","right":"key","type":"integer"}]}}`),
		Binding: json.RawMessage(`{"environment_sha256":"` + env + `","tool_artifact_sha256":"` + strings.Repeat("a", 64) + `","support_artifact_sha256":"` + digest + `"}`)}
	spec, err := s.Prepare(t.Context(), op)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.InputFiles) != 2 || len(spec.OutputFiles) != 1 || spec.OutputFiles[0] != "comparison.json" || len(index.seen) != 0 {
		t.Fatalf("invalid prepared process: inputs=%d outputs=%v reads=%d", len(spec.InputFiles), spec.OutputFiles, len(index.seen))
	}
	for i, want := range []artifact.BoundUse{
		{RunID: "run", StepKey: "compare", AttemptID: "att", OperationID: "op", Slot: "left", Ref: contract.Ref{ID: "a", Version: "1"}, Kind: contract.Ref{ID: "comparison-jsonl", Version: "v1"}},
		{RunID: "run", StepKey: "compare", AttemptID: "att", OperationID: "op", Slot: "right", Ref: contract.Ref{ID: "b", Version: "3"}, Kind: contract.Ref{ID: "comparison-jsonl", Version: "v1"}},
	} {
		if _, err := spec.InputFiles[i].Open(t.Context()); !errors.Is(err, artifact.ErrUnavailable) {
			t.Fatalf("unbound %s read: %v", want.Slot, err)
		}
		if index.seen[i] != want {
			t.Fatalf("incorrect binding: %+v", index.seen[i])
		}
	}
	if err := os.WriteFile(filepath.Join(root, "duckdb.py"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prepare(t.Context(), op); err == nil {
		t.Fatal("changed package accepted")
	}
	if err := os.Remove(filepath.Join(root, "duckdb.py")); err != nil {
		t.Fatal(err)
	}
	op.Binding = json.RawMessage(`{"environment_sha256":"` + env + `","tool_artifact_sha256":"` + strings.Repeat("a", 64) + `","support_artifact_sha256":"changed"}`)
	if _, err := s.Prepare(t.Context(), op); err == nil {
		t.Fatal("changed adapter accepted")
	}
}
