package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const comparisonOutput = "comparison.json"
const maxComparisonOutput = 32 * 1024 * 1024

// ErrInvalidComparisonResult signals incomplete or inconsistent tool output.
var ErrInvalidComparisonResult = errors.New("invalid data comparison result")

// ComparisonCollector publishes the original operation's verified difference file.
type ComparisonCollector struct {
	Executor  ProcessOutputReader
	Artifacts ArtifactPublisher
}

type comparisonResult struct {
	Summary map[string]*int              `json:"summary"`
	Keys    []capability.ComparisonField `json:"key_mapping"`
	Invalid struct {
		Left  []int `json:"left"`
		Right []int `json:"right"`
	} `json:"invalid_key_lines"`
	Differences []comparisonDifference `json:"differences"`
}

func verifyComparison(body []byte, mapping capability.ComparisonMapping) (contract.ComparisonCounts, error) {
	var result comparisonResult
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if len(body) > maxComparisonOutput || !json.Valid(body) || decoder.Decode(&result) != nil ||
		!slices.Equal(result.Keys, mapping.Keys) {
		return contract.ComparisonCounts{}, ErrInvalidComparisonResult
	}
	counts, valid := result.verifiedCounts(mapping.Fields)
	if !valid {
		return contract.ComparisonCounts{}, ErrInvalidComparisonResult
	}
	return counts, nil
}

type comparisonDifference struct {
	Key       []string                     `json:"key"`
	Left      int                          `json:"left_rows"`
	Right     int                          `json:"right_rows"`
	Presence  string                       `json:"presence,omitempty"`
	LeftLine  int                          `json:"left_line,omitempty"`
	RightLine int                          `json:"right_line,omitempty"`
	Fields    []capability.ComparisonField `json:"changed_fields,omitempty"`
}

// Collect reads only the original operation's declared output. The result
// describes the supplied rows and carries no assertion of target completeness.
func (c ComparisonCollector) Collect(ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) (artifact.Record, contract.ComparisonCounts, error) {
	if c.Executor == nil || c.Artifacts == nil || ref.Handle == "" || op.RunID == "" || op.AttemptID == "" || op.OperationID == "" ||
		ref.RunID != op.RunID || ref.AttemptID != op.AttemptID || ref.OperationID != op.OperationID {
		return artifact.Record{}, contract.ComparisonCounts{}, ErrInvalidComparisonResult
	}
	var intent capability.ComparisonIntent
	if err := json.Unmarshal(op.Payload, &intent); err != nil {
		return artifact.Record{}, contract.ComparisonCounts{}, err
	}
	mapping, err := capability.DecodeComparisonMapping(intent.Mapping)
	if err != nil || intent.Left == nil || intent.Right == nil || !intent.Left.Valid() || !intent.Right.Valid() {
		return artifact.Record{}, contract.ComparisonCounts{}, ErrInvalidComparisonResult
	}
	reader, err := c.Executor.OpenOutput(ctx, ref, comparisonOutput)
	if errors.Is(err, fs.ErrNotExist) {
		err = ErrInvalidComparisonResult
	}
	if err != nil {
		return artifact.Record{}, contract.ComparisonCounts{}, err
	}
	body, readErr := io.ReadAll(io.LimitReader(reader, maxComparisonOutput+1))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return artifact.Record{}, contract.ComparisonCounts{}, err
	}
	counts, err := verifyComparison(body, mapping)
	if err != nil {
		return artifact.Record{}, contract.ComparisonCounts{}, err
	}
	record, err := c.Artifacts.Publish(ctx, artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "result"},
		Kind:     capability.ComparisonResultRef, OriginalName: comparisonOutput,
	}, bytes.NewReader(body), maxComparisonOutput)
	if err != nil {
		return artifact.Record{}, contract.ComparisonCounts{}, err
	}
	return record, counts, nil
}

func (r comparisonResult) verifiedCounts(fields []capability.ComparisonField) (contract.ComparisonCounts, bool) {
	left, right, compared := r.Summary["left_rows"], r.Summary["right_rows"], r.Summary["field_compared_keys"]
	if left == nil || right == nil || compared == nil || r.Invalid.Left == nil || r.Invalid.Right == nil || r.Differences == nil ||
		*left < 0 || *right < 0 || *left > capability.ComparisonInputMaxRows || *right > capability.ComparisonInputMaxRows ||
		*compared < 0 || *compared > min(*left, *right) || len(r.Differences) > *left+*right ||
		!validComparisonLines(r.Invalid.Left, *left) || !validComparisonLines(r.Invalid.Right, *right) {
		return contract.ComparisonCounts{}, false
	}
	actual := contract.ComparisonCounts{LeftInvalid: len(r.Invalid.Left), RightInvalid: len(r.Invalid.Right), FieldCompared: *compared}
	actual.LeftRows, actual.RightRows = actual.LeftInvalid+*compared, actual.RightInvalid+*compared
	seen := make(map[string]bool, len(r.Differences))
	for _, d := range r.Differences {
		if !validComparisonKey(d.Key, r.Keys) || d.Left < 0 || d.Right < 0 || d.Left > *left || d.Right > *right || d.Left+d.Right == 0 {
			return contract.ComparisonCounts{}, false
		}
		key, _ := json.Marshal(d.Key)
		if seen[string(key)] || !addComparisonDifference(&actual, d, fields) {
			return contract.ComparisonCounts{}, false
		}
		seen[string(key)] = true
	}
	return actual, actual.FieldDifferenceKeys <= actual.FieldCompared && matchesComparisonSummary(actual, r.Summary)
}

var decimalComparisonKey = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

func validComparisonKey(parts []string, keys []capability.ComparisonField) bool {
	if len(parts) != len(keys) {
		return false
	}
	for i, part := range parts {
		switch keys[i].Type {
		case "string":
			if part == "" {
				return false
			}
		case "integer":
			if !decimalComparisonKey.MatchString(part) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func matchesComparisonSummary(s contract.ComparisonCounts, provided map[string]*int) bool {
	expected := map[string]int{
		"left_rows": s.LeftRows, "right_rows": s.RightRows,
		"left_invalid_key_rows": s.LeftInvalid, "right_invalid_key_rows": s.RightInvalid,
		"missing_keys": s.Missing, "extra_keys": s.Extra, "pending_keys": s.Pending,
		"left_duplicate_keys": s.LeftDuplicates, "right_duplicate_keys": s.RightDuplicates,
		"left_extra_duplicate_rows": s.LeftExtraRows, "right_extra_duplicate_rows": s.RightExtraRows,
		"field_compared_keys": s.FieldCompared, "field_difference_keys": s.FieldDifferenceKeys,
		"field_difference_items": s.FieldDifferenceItems,
	}
	if len(provided) != len(expected) {
		return false
	}
	for name, want := range expected {
		if got := provided[name]; got == nil || *got != want {
			return false
		}
	}
	return true
}

func validComparisonLines(lines []int, rows int) bool {
	previous := 0
	for _, line := range lines {
		if line <= previous {
			return false
		}
		previous = line
	}
	return len(lines) <= rows
}

func addComparisonDifference(s *contract.ComparisonCounts, d comparisonDifference, fields []capability.ComparisonField) bool {
	if d.Left == 1 && d.Right == 1 {
		if d.Presence != "" || d.LeftLine <= 0 || d.RightLine <= 0 || len(d.Fields) == 0 {
			return false
		}
		seen := make(map[capability.ComparisonField]bool, len(d.Fields))
		for _, field := range d.Fields {
			if seen[field] || !slices.Contains(fields, field) {
				return false
			}
			seen[field] = true
		}
		s.FieldDifferenceKeys++
		s.FieldDifferenceItems += len(d.Fields)
		return true
	}
	if d.LeftLine != 0 || d.RightLine != 0 || len(d.Fields) != 0 {
		return false
	}
	presence := ""
	switch {
	case d.Left == 0 && s.LeftInvalid > 0, d.Right == 0 && s.RightInvalid > 0:
		presence = "pending"
		s.Pending++
	case d.Left == 0:
		presence = "extra"
		s.Extra++
	case d.Right == 0:
		presence = "missing"
		s.Missing++
	}
	if d.Presence != presence {
		return false
	}
	s.LeftRows += d.Left
	s.RightRows += d.Right
	if d.Left > 1 {
		s.LeftDuplicates++
		s.LeftExtraRows += d.Left - 1
	}
	if d.Right > 1 {
		s.RightDuplicates++
		s.RightExtraRows += d.Right - 1
	}
	return true
}
