package catalog

import (
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestCatalogObjectDefaults(t *testing.T) {
	load := func(value string) (*Catalog, error) {
		files := testFiles(t)
		files[recordFile].Data = []byte(strings.Replace(string(files[recordFile].Data), "parameters:", "parameters:\n    options: {type: object, default: "+value+"}", 1))
		return Load(files, testRegistry())
	}
	for _, invalid := range []string{"{nested: [{bad: .nan}]}", "{nested: {1: invalid}}"} {
		if _, err := load(invalid); err == nil || !strings.Contains(err.Error(), "spec.parameters.options.default") {
			t.Errorf("accepted unusable JSON default %s: %v", invalid, err)
		}
	}
	c, err := load("{nested: [{value: original}]}")
	if err != nil {
		t.Fatal(err)
	}
	ref := contract.Ref{ID: "traffic.http.record", Version: "v1"}
	nested := func(cap contract.Capability) map[string]any {
		return cap.Spec.Parameters["options"].Default.(map[string]any)["nested"].([]any)[0].(map[string]any)
	}
	first, _ := c.Capability(ref)
	nested(first)["value"] = "modified"
	if nested(c.Search(Query{})[0])["value"] != "original" {
		t.Fatal("exact read modified catalog")
	}
	for range 8 {
		t.Run("independent", func(t *testing.T) {
			t.Parallel()
			nested(c.Search(Query{})[0])["value"] = "changed"
			again, _ := c.Capability(ref)
			if nested(again)["value"] != "original" {
				t.Fatal("search modified catalog")
			}
		})
	}
}

func TestNumericDefaultBounds(t *testing.T) {
	for _, tc := range []struct {
		name, parameter string
		valid           bool
	}{
		{"at limit", "type: integer, maximum: 9007199254740992, default: 9007199254740992", true},
		{"over limit", "type: integer, maximum: 9007199254740992, default: 9007199254740993", false},
		{"negative", "type: number, minimum: -9007199254740992, default: -9007199254740993", false},
		{"unsigned", "type: integer, maximum: 10000000000000000000, default: 10000000000000000001", false},
		{"fraction", "type: number, minimum: 0.1, default: 0.1", true},
		{"nonfinite", "type: number, default: .inf", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := testFiles(t), testFiles(t)
			after[recordFile].Data = []byte(strings.Replace(string(after[recordFile].Data), "parameters:", "parameters:\n    limit: {required: true, "+tc.parameter+"}", 1))
			_, loadErr := Load(after, testRegistry())
			for stage, err := range map[string]error{"load": loadErr, "compatibility": CheckCompatibility(before, after)} {
				if tc.valid && err != nil || !tc.valid && (err == nil || !strings.Contains(err.Error(), "spec.parameters.limit.default")) {
					t.Errorf("%s: expected valid=%t, got %v", stage, tc.valid, err)
				}
			}
		})
	}
}
