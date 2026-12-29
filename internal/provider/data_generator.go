package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dataset"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const generatedDataset = "dataset.jsonl"
const generatorManifest = "generation.json"

var ErrInvalidGeneratedDataset = errors.New("invalid project generator output")

// GeneratorStrategy runs only the deployment-pinned project generator.
type GeneratorStrategy struct {
	Python ComparisonStrategy
	Script []byte
}

func (s GeneratorStrategy) Prepare(ctx context.Context, op contract.OperationIntent) (executor.ProcessSpec, error) {
	if err := ctx.Err(); err != nil {
		return executor.ProcessSpec{}, err
	}
	intent, err := capability.ReadGeneratorIntent(op.Payload)
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	var binding struct {
		Environment string `json:"environment_sha256"`
		Python      string `json:"tool_artifact_sha256"`
		Script      string `json:"support_artifact_sha256"`
	}
	if json.Unmarshal(op.Binding, &binding) != nil || len(binding.Python) != 64 || len(s.Script) == 0 ||
		binding.Script != fmt.Sprintf("%x", sha256.Sum256(s.Script)) {
		return executor.ProcessSpec{}, errors.New("generator differs from frozen tool binding")
	}
	if err := s.Python.verifyEnvironment(ctx, binding.Environment); err != nil {
		return executor.ProcessSpec{}, err
	}
	spec := executor.ProcessSpec{
		Executable: s.Python.Python, SHA256: binding.Python, MaxExecutableBytes: s.Python.MaxExecutableBytes, MaxLogBytes: s.Python.MaxLogBytes,
		Environment:  []string{"PYTHONHOME=" + s.Python.PythonHome, "PYTHONPATH=" + s.Python.PackageDirectory, "TMPDIR=."},
		Arguments:    []string{"-B", "-P", "-S", "generate.py", strconv.Itoa(intent.Rows), intent.KeyField, "outputs/" + generatedDataset, "outputs/" + generatorManifest},
		SupportFiles: map[string][]byte{"generate.py": s.Script},
		OutputFiles:  []string{generatedDataset, generatorManifest},
	}
	if intent.DatasetStep != "" {
		spec.InputFiles = append(spec.InputFiles, scriptDataset(op, intent.DatasetStep, s.Python.Artifacts, s.Python.Uses))
		spec.Arguments = append(spec.Arguments, scriptDatasetName)
	}
	return specWithProjectFiles(spec, op, s.Python.Artifacts, s.Python.Uses, intent.Script, intent.Template, "generate.py", s.Script, intent.MatchesTemplate)
}
func specWithProjectFiles(spec executor.ProcessSpec, op contract.OperationIntent, store *artifact.Lifecycle, uses artifact.BoundUseReader, script, template contract.Ref, name string, approved []byte, matches func([]byte) bool) (executor.ProcessSpec, error) {
	for _, file := range []struct {
		slot, name string
		ref, kind  contract.Ref
	}{
		{"script", name, script, capability.ProjectScriptRef},
		{"template", "parameters.json", template, capability.ParameterTemplateRef},
	} {
		if !file.ref.Valid() {
			continue
		}
		if store == nil || uses == nil {
			return executor.ProcessSpec{}, artifact.ErrUnavailable
		}
		if file.slot == "script" {
			delete(spec.SupportFiles, name)
		}
		use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID, Slot: file.slot, Ref: file.ref, Kind: file.kind}
		spec.InputFiles = append(spec.InputFiles, executor.InputFile{Name: file.name, MaxBytes: 1 << 20, Open: func(ctx context.Context) (io.ReadCloser, error) {
			reader, err := store.OpenBound(ctx, uses, use)
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
			if err = errors.Join(err, reader.Close()); err != nil {
				return nil, err
			}
			if len(data) > 1<<20 || file.slot == "script" && !bytes.Equal(data, approved) || file.slot == "template" && !matches(data) {
				return nil, artifact.ErrIntegrity
			}
			return io.NopCloser(bytes.NewReader(data)), nil
		}})
	}
	return spec, nil
}

// GeneratorCollector checks the actual content after original process exit.
type GeneratorCollector struct {
	Executor  ProcessOutputReader
	Artifacts ArtifactPublisher
}

func (c GeneratorCollector) Collect(ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) (artifact.Record, contract.DatasetCoverage, error) {
	var empty contract.DatasetCoverage
	if c.Executor == nil || c.Artifacts == nil || ref.Handle == "" || ref.RunID != op.RunID || ref.AttemptID != op.AttemptID || ref.OperationID != op.OperationID {
		return artifact.Record{}, empty, ErrInvalidGeneratedDataset
	}
	intent, err := capability.ReadGeneratorIntent(op.Payload)
	if err != nil {
		return artifact.Record{}, empty, err
	}
	manifest, err := c.output(ctx, ref, generatorManifest, 4096)
	if err != nil {
		return artifact.Record{}, empty, err
	}
	var declared struct {
		Rows *int `json:"reported_rows"`
	}
	if json.Unmarshal(manifest, &declared) != nil || declared.Rows == nil || *declared.Rows < 0 || *declared.Rows > capability.ComparisonInputMaxRows {
		return artifact.Record{}, empty, ErrInvalidGeneratedDataset
	}
	body, err := c.output(ctx, ref, generatedDataset, capability.ComparisonInputMaxBytes)
	if err != nil {
		return artifact.Record{}, empty, err
	}
	coverage, err := verifiedDataset(ctx, body, intent, *declared.Rows)
	if err != nil {
		return artifact.Record{}, empty, err
	}
	record, err := c.Artifacts.Publish(ctx, artifact.PublicationSpec{Identity: artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "dataset"},
		ReportedRows: declared.Rows, Kind: capability.ComparisonInputRef, OriginalName: generatedDataset}, bytes.NewReader(body), capability.ComparisonInputMaxBytes)
	return record, coverage, err
}

func (c GeneratorCollector) output(ctx context.Context, ref executor.ProcessRef, name string, limit int64) ([]byte, error) {
	r, err := c.Executor.OpenOutput(ctx, ref, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrInvalidGeneratedDataset
	}
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(r, limit+1))
	if err := errors.Join(readErr, r.Close()); err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, ErrInvalidGeneratedDataset
	}
	return body, nil
}

func verifiedDataset(ctx context.Context, body []byte, intent capability.GeneratorIntent, reported int) (contract.DatasetCoverage, error) {
	result := contract.DatasetCoverage{Requested: intent.Rows, Reported: reported}
	if !utf8.Valid(body) {
		return result, ErrInvalidGeneratedDataset
	}
	seen := make(map[string]bool)
	for row := range bytes.SplitSeq(body, []byte("\n")) {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if len(bytes.Trim(row, " \t\r\f\v")) == 0 {
			continue
		}
		var values map[string]json.RawMessage
		var key string
		if len(result.Keys) >= intent.Rows || !dataset.ValidRow(row) || json.Unmarshal(row, &values) != nil ||
			json.Unmarshal(values[intent.KeyField], &key) != nil || key == "" || len(key) > 512 || seen[key] {
			return result, ErrInvalidGeneratedDataset
		}
		seen[key] = true
		result.Keys = append(result.Keys, key)
	}
	result.Verified = len(result.Keys)
	if result.Verified == 0 {
		return result, ErrInvalidGeneratedDataset
	}
	slices.Sort(result.Keys)
	return result, nil
}
