package planner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ParameterSource identifies where a preview's effective parameter came from.
type ParameterSource string

const (
	// FromOverride is an explicitly allowed override for this preview.
	FromOverride ParameterSource = "override"
	// FromScenario is an explicit value in the saved scenario version.
	FromScenario ParameterSource = "scenario"
	// FromDefault is a default declared by the pinned capability version.
	FromDefault ParameterSource = "default"
)

// ParameterBounds are current deployment limits in the capability's declared unit.
type ParameterBounds struct {
	Minimum *float64
	Maximum *float64
}

// ParameterPolicy sets deployment hard limits.
type ParameterPolicy struct {
	HardBounds map[string]ParameterBounds
}

// EffectiveParameter retains the normalized value, source and declared unit.
type EffectiveParameter struct {
	Value  json.RawMessage `json:"value"`
	Source ParameterSource `json:"source"`
	Unit   string          `json:"unit,omitempty"`
}

// ResolveParameters merges effective values without modifying the saved configuration.
// Omitted optional fields do not appear in the result.
func ResolveParameters(step string, schema map[string]contract.Parameter, saved, overrides map[string]json.RawMessage, policy ParameterPolicy) (map[string]EffectiveParameter, error) {
	for _, name := range sortedKeys(saved) {
		if _, known := schema[name]; !known {
			return nil, parameterError(step, name, "unknown saved parameter")
		}
	}
	for _, name := range sortedKeys(overrides) {
		if _, known := schema[name]; !known || !schema[name].AllowOverride {
			return nil, parameterError(step, name, "parameter override is not allowed")
		}
	}

	result := make(map[string]EffectiveParameter, len(schema))
	for _, name := range sortedKeys(schema) {
		spec := schema[name]
		raw, source, err := parameterValue(name, spec, saved, overrides)
		if err != nil {
			return nil, parameterError(step, name, err.Error())
		}
		if source == "" {
			continue
		}
		value, err := validateParameterValue(raw, spec, policy.HardBounds[name])
		if err != nil {
			return nil, parameterError(step, name, err.Error())
		}
		result[name] = EffectiveParameter{Value: value, Source: source, Unit: spec.Unit}
	}
	return result, nil
}

func parameterValue(name string, spec contract.Parameter, saved, overrides map[string]json.RawMessage) (json.RawMessage, ParameterSource, error) {
	if raw, ok := overrides[name]; ok {
		return raw, FromOverride, nil
	}
	if raw, ok := saved[name]; ok {
		return raw, FromScenario, nil
	}
	if spec.Default != nil {
		raw, err := json.Marshal(spec.Default)
		return raw, FromDefault, err
	}
	if spec.Required {
		return nil, "", fmt.Errorf("required value missing")
	}
	return nil, "", nil
}

func validateParameterValue(raw json.RawMessage, spec contract.Parameter, hard ParameterBounds) (json.RawMessage, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("expected one JSON value")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode parameter: %w", err)
	}
	if !matchesType(value, spec.Type) {
		return nil, fmt.Errorf("expected %s", spec.Type)
	}
	if number, ok := value.(json.Number); ok {
		number = normalizeNumber(number)
		if exceedsBounds(number, spec.Minimum, spec.Maximum) {
			return nil, fmt.Errorf("value outside capability limits")
		}
		if exceedsBounds(number, hard.Minimum, hard.Maximum) {
			return nil, fmt.Errorf("value outside deployment hard limits")
		}
		if spec.Type == "integer" {
			digits, exponent, scientific := strings.Cut(string(number), "e")
			switch {
			case !scientific:
				value = number
			default:
				// Keep ordinary integer JSON tokens usable with typed Go adapters.
				zeros, err := strconv.Atoi(exponent)
				if err == nil && zeros > 0 && zeros <= 19 {
					value = json.Number(digits + strings.Repeat("0", zeros))
				}
			}
		}
	}
	return json.Marshal(value)
}

func matchesType(value any, kind string) bool {
	switch value := value.(type) {
	case bool:
		return kind == "boolean"
	case string:
		return kind == "string"
	case map[string]any:
		return kind == "object"
	case json.Number:
		return kind == "number" || kind == "integer" && !strings.Contains(string(normalizeNumber(value)), "e-")
	case []any:
		if kind != "array" {
			return false
		}
		for _, item := range value {
			switch item.(type) {
			case bool, string, json.Number:
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

func exceedsBounds(number json.Number, min, max *float64) bool {
	bound := func(n float64) json.Number {
		return normalizeNumber(json.Number(strconv.FormatFloat(n, 'g', -1, 64)))
	}
	return min != nil && compareDecimal(number, bound(*min)) < 0 ||
		max != nil && compareDecimal(number, bound(*max)) > 0
}

// compareDecimal compares normalized numbers without rounding to a float or
// allocating space proportional to their exponent.
func compareDecimal(left, right json.Number) int {
	l, r := string(left), string(right)
	if l == r {
		return 0
	}
	leftNegative, rightNegative := strings.HasPrefix(l, "-"), strings.HasPrefix(r, "-")
	switch {
	case leftNegative != rightNegative:
		if leftNegative {
			return -1
		}
		return 1
	case l == "0":
		return -1
	case r == "0":
		return 1
	}
	ld, lm := decimalMagnitude(strings.TrimPrefix(l, "-"))
	rd, rm := decimalMagnitude(strings.TrimPrefix(r, "-"))
	result := lm.Cmp(rm)
	if result == 0 {
		// Both coefficients have trailing zeroes removed. At equal magnitude,
		// a shorter matching coefficient is followed only by implicit zeroes.
		result = strings.Compare(ld, rd)
	}
	if leftNegative {
		return -result
	}
	return result
}

func decimalMagnitude(value string) (string, *big.Int) {
	digits, exponent, _ := strings.Cut(value, "e")
	magnitude := new(big.Int)
	if exponent != "" {
		magnitude.SetString(exponent, 10)
	}
	magnitude.Add(magnitude, big.NewInt(int64(len(digits))))
	return digits, magnitude
}

func parameterError(step, name, detail string) error {
	return &RelationshipError{Step: step, Field: "parameters." + name, Detail: detail}
}

// Recheck the stored values only. Applying a new default here would change
// the operation represented by the original execution digest.
func checkFrozenParameters(step ExecutionStep, schema map[string]contract.Parameter) error {
	for _, name := range sortedKeys(step.Parameters) {
		value := step.Parameters[name]
		spec, ok := schema[name]
		if !ok {
			return parameterError(step.ID, name, "frozen parameter no longer declared")
		}
		if value.Unit != spec.Unit {
			return parameterError(step.ID, name, "parameter unit changed")
		}
		if _, err := validateParameterValue(value.Value, spec, value.HardBounds); err != nil {
			return parameterError(step.ID, name, err.Error())
		}
	}
	for _, name := range sortedKeys(schema) {
		// A compatible declaration may add a defaulted field after freeze.
		// Its default belongs only to new previews, even for required fields.
		spec := schema[name]
		if _, ok := step.Parameters[name]; !ok && spec.Required && spec.Default == nil {
			return parameterError(step.ID, name, "required value absent from frozen plan")
		}
	}
	return nil
}
