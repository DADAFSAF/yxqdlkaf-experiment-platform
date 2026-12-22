package bootstrap

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
)

func TestHarnessRegisteredInputs(t *testing.T) {
	for _, tc := range []struct {
		kind, raw string
		want      bool
	}{
		{"date", `"2024-02-29"`, true},
		{"date", `"2025-02-29"`, false},
		{"date", `"0000-01-01"`, false},
		{"integer", "9223372036854775807", true},
		{"integer", "9223372036854775808", false},
		{"integer", "true", false},
		{"boolean", "false", true},
		{"boolean", `"true"`, false},
		{"string", `"a\nb"`, false},
		{"primitive", "null", false},
		{"primitive", "0", true},
		{"", `"unregistered"`, false},
	} {
		if harnessInputValue([]byte(tc.raw), tc.kind) != tc.want {
			t.Errorf("unexpected admission for %s input %s", tc.kind, tc.raw)
		}
	}
}

func TestHarnessModeAndBudgetMustAgree(t *testing.T) {
	if !capability.ValidHarnessBudget("check", nil) || !capability.ValidHarnessBudget("investigate", map[string]int{"model_calls": 2}) {
		t.Fatal("valid budget rejected")
	}
	for _, tc := range []struct {
		mode   string
		budget map[string]int
	}{
		{"check", map[string]int{"model_calls": 1}},
		{"investigate", nil},
		{"investigate", map[string]int{"model_calls": 33}},
		{"check", map[string]int{"execution_seconds": 0}},
		{"check", map[string]int{"queue_seconds": 3601}},
		{"check", map[string]int{"tool_calls": 49}},
		{"check", map[string]int{"tokens": 1}},
		{"unknown", nil},
	} {
		if capability.ValidHarnessBudget(tc.mode, tc.budget) {
			t.Errorf("accepted %s with %v", tc.mode, tc.budget)
		}
	}
}
