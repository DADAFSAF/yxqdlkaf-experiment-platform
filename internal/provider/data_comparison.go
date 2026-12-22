package provider

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python"
	duckdbtool "github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/duckdb"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// ComparisonStrategy stages a pair of protected samples for a deployment-owned
// Python interpreter and its installed DuckDB package.
type ComparisonStrategy struct {
	Libraries                            *python.EnvironmentCache
	Python, PythonHome, PackageDirectory string
	MaxExecutableBytes                   int64
	MaxLogBytes                          int
	Artifacts                            *artifact.Lifecycle
	Uses                                 artifact.BoundUseReader
}

func (s ComparisonStrategy) verifyEnvironment(ctx context.Context, expected string) error {
	if expected == "" {
		return errors.New("missing frozen Python environment")
	}
	got, err := s.Libraries.Digest(ctx, s.PythonHome, s.PackageDirectory)
	if err != nil {
		return err
	}
	if got != expected {
		return errors.New("deployed Python libraries differ from frozen plan")
	}
	return nil
}

// Prepare translates only the original operation. Each input is opened
// independently by Executor through the corresponding committed use.
func (s ComparisonStrategy) Prepare(ctx context.Context, op contract.OperationIntent) (executor.ProcessSpec, error) {
	if err := ctx.Err(); err != nil {
		return executor.ProcessSpec{}, err
	}
	if s.Artifacts == nil || s.Uses == nil || !filepath.IsAbs(s.Python) || !filepath.IsAbs(s.PythonHome) || !filepath.IsAbs(s.PackageDirectory) {
		return executor.ProcessSpec{}, errors.New("comparison requires deployed Python, packages and protected input storage")
	}
	var intent capability.ComparisonIntent
	decoder := json.NewDecoder(bytes.NewReader(op.Payload))
	decoder.DisallowUnknownFields()
	if !json.Valid(op.Payload) || decoder.Decode(&intent) != nil || intent.Left == nil || intent.Right == nil || !intent.Left.Valid() || !intent.Right.Valid() {
		return executor.ProcessSpec{}, errors.New("comparison requires two file versions and a mapping")
	}
	if _, err := capability.DecodeComparisonMapping(intent.Mapping); err != nil {
		return executor.ProcessSpec{}, err
	}
	var binding struct {
		Environment string `json:"environment_sha256"`
		Python      string `json:"tool_artifact_sha256"`
		Adapter     string `json:"support_artifact_sha256"`
	}
	script, digest := duckdbtool.Adapter()
	if err := json.Unmarshal(op.Binding, &binding); err != nil {
		return executor.ProcessSpec{}, err
	}
	if raw, err := hex.DecodeString(binding.Python); err != nil || len(raw) != 32 || digest != binding.Adapter {
		return executor.ProcessSpec{}, errors.New("comparison tool differs from frozen binding")
	}
	inputs := func(slot string, version contract.Ref) executor.InputFile {
		use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
			Slot: slot, Ref: version, Kind: capability.ComparisonInputRef}
		return executor.InputFile{Name: slot + ".jsonl", MaxBytes: capability.ComparisonInputMaxBytes,
			Open: func(ctx context.Context) (io.ReadCloser, error) { return s.Artifacts.OpenBound(ctx, s.Uses, use) }}
	}
	if err := s.verifyEnvironment(ctx, binding.Environment); err != nil {
		return executor.ProcessSpec{}, err
	}
	return executor.ProcessSpec{
		Executable: s.Python, SHA256: binding.Python, MaxExecutableBytes: s.MaxExecutableBytes, MaxLogBytes: s.MaxLogBytes,
		Environment:  []string{"PYTHONHOME=" + s.PythonHome, "PYTHONPATH=" + s.PackageDirectory, "TMPDIR=."},
		Arguments:    []string{"-B", "-P", "-S", "compare.py", "left.jsonl", "right.jsonl", "mapping.json", "--output", "outputs/" + comparisonOutput},
		InputFiles:   []executor.InputFile{inputs("left", *intent.Left), inputs("right", *intent.Right)},
		SupportFiles: map[string][]byte{"compare.py": script, "mapping.json": intent.Mapping},
		OutputFiles:  []string{comparisonOutput},
	}, nil
}
