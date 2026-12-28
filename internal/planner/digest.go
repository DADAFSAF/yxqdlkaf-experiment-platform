package planner

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ExecutionDigest hashes the canonical executable contents of a frozen snapshot.
// Adapter payloads must already use the units and order defined by their contract.
func ExecutionDigest(execution Execution) (string, error) {
	execution.Steps = slices.Clone(execution.Steps)
	for i := range execution.Steps {
		step := &execution.Steps[i]
		// Keep the effective provider in the digest. How it was selected and
		// where the step was imported from are diagnostic metadata.
		step.Basis = ""
		step.Origin = nil
		step.Dependencies = slices.Clone(step.Dependencies)
		slices.SortFunc(step.Dependencies, func(a, b scenario.Dependency) int {
			if order := strings.Compare(a.Step, b.Step); order != 0 {
				return order
			}
			return strings.Compare(string(a.Gate), string(b.Gate))
		})
		step.Dependencies = slices.Compact(step.Dependencies)
	}
	body, err := canonicalJSON(execution)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func validDigest(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && value == strings.ToLower(value)
}

func canonicalJSON(value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	return json.Marshal(normalizeNumbers(decoded))
}

func normalizeNumbers(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, item := range value {
			value[key] = normalizeNumbers(item)
		}
	case []any:
		for i, item := range value {
			value[i] = normalizeNumbers(item)
		}
	case json.Number:
		return normalizeNumber(value)
	}
	return value
}

// The decoder has already validated the syntax. Keeping a decimal exponent
// avoids float rounding and avoids allocating a zero for every exponent digit.
func normalizeNumber(value json.Number) json.Number {
	mantissa, exp, _ := strings.Cut(strings.ToLower(string(value)), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(strings.TrimPrefix(whole, "-")+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	exponent := new(big.Int)
	if exp != "" {
		exponent.SetString(exp, 10)
	}
	exponent.Add(exponent, big.NewInt(int64(len(digits)-len(trimmed)-len(fraction))))
	if strings.HasPrefix(whole, "-") {
		trimmed = "-" + trimmed
	}
	if exponent.Sign() == 0 {
		return json.Number(trimmed)
	}
	return json.Number(trimmed + "e" + exponent.String())
}
