package capability

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const ComparisonAdapter = "dataset-comparison"
const ComparisonImplementation = "duckdb-comparison"
const ComparisonInputMaxBytes = 16 * 1024 * 1024
const ComparisonInputMaxRows = 10_000

var ComparisonRef = contract.Ref{ID: "data.compare", Version: "v1"}
var ComparisonInputRef = contract.Ref{ID: "comparison-jsonl", Version: "v1"}
var ComparisonResultRef = contract.Ref{ID: "data-comparison-result", Version: "v1"}

// ComparisonField maps literal JSON object properties without coercion.
type ComparisonField struct {
	Left  string `json:"left"`
	Right string `json:"right"`
	Type  string `json:"type,omitempty"`
}

// ComparisonMapping freezes ordered key fields and optional comparison fields.
type ComparisonMapping struct {
	Keys   []ComparisonField `json:"keys"`
	Fields []ComparisonField `json:"fields,omitempty"`
}

// DecodeComparisonMapping validates the v1 adapter's JSONL field contract.
func DecodeComparisonMapping(data json.RawMessage) (ComparisonMapping, error) {
	var mapping ComparisonMapping
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if len(data) > 65536 || !json.Valid(data) || decoder.Decode(&mapping) != nil || len(mapping.Keys) == 0 {
		return ComparisonMapping{}, errors.New("comparison mapping requires typed key fields")
	}
	if !validComparisonFields(mapping.Keys, true) || !validComparisonFields(mapping.Fields, false) {
		return ComparisonMapping{}, errors.New("invalid or repeated comparison field mapping")
	}
	return mapping, nil
}

func validComparisonFields(fields []ComparisonField, keys bool) bool {
	left, right := make(map[string]bool, len(fields)), make(map[string]bool, len(fields))
	for _, field := range fields {
		if strings.TrimSpace(field.Left) == "" || strings.TrimSpace(field.Right) == "" ||
			left[field.Left] || right[field.Right] {
			return false
		}
		if keys && field.Type != "integer" && field.Type != "string" || !keys && field.Type != "" {
			return false
		}
		left[field.Left], right[field.Right] = true, true
	}
	return true
}

// ComparisonIntent carries the mapping pinned by Planner. Runtime binds the
// exact artifact versions before recording the operation.
type ComparisonIntent struct {
	Left    *contract.Ref   `json:"left,omitempty"`
	Right   *contract.Ref   `json:"right,omitempty"`
	Mapping json.RawMessage `json:"mapping"`
}
