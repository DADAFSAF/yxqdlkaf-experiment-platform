package catalog

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestContractCompatibility(t *testing.T) {
	base := testFiles(t)
	for _, tc := range []struct{ name, file, from, to, issue string }{
		{"default", recordFile, "default: 300", "default: 15", ""},
		{"optional", recordFile, "parameters:", "parameters:\n    newField: {type: string}", ""},
		{"required with default", recordFile, "parameters:", "parameters:\n    newField: {type: integer, required: true, default: 0}", ""},
		{"required", recordFile, "parameters:", "parameters:\n    newField: {type: string, required: true}", "parameters.newField.required"},
		{"removed", recordFile, "durationSeconds:", "length:", "parameters.durationSeconds"},
		{"unit", recordFile, "unit: s", "unit: ms", "parameters.durationSeconds"},
		{"limit", recordFile, "minimum: 1", "minimum: 2", "parameters.durationSeconds"},
		{"optional input", recordFile, "inputs: []", "inputs: [{name: custom, type: sample, version: v1, optional: true}]", ""},
		{"required input", recordFile, "inputs: []", "inputs: [{name: custom, type: sample, version: v1}]", "inputs.custom"},
		{"optional output", recordFile, "name: capture,", "name: capture, optional: true,", "outputs.capture"},
		{"slot", recordFile, "type: http-capture", "type: another", "outputs.capture"},
		{"override", recordFile, "allowOverride: true", "allowOverride: false", "parameters.durationSeconds"},
		{"stop", toolFile, ", stop, collect", ", collect", "operations.stop"},
		{"support", toolFile, "traffic.http.record", "traffic.http.other", "supports.traffic.http.record@v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := testFiles(t)
			source := string(after[tc.file].Data)
			if !strings.Contains(source, tc.from) {
				t.Fatal("fixture changed")
			}
			after[tc.file].Data = []byte(strings.Replace(source, tc.from, tc.to, 1))
			err := CheckCompatibility(base, after)
			if tc.issue == "" && err != nil || tc.issue != "" && (err == nil || !strings.Contains(err.Error(), tc.issue)) {
				t.Fatal(err)
			}
			if tc.issue != "" {
				after[tc.file].Data = []byte(strings.Replace(string(after[tc.file].Data), "version: v1", "version: v2", 1))
				if err := CheckCompatibility(base, after); err != nil {
					t.Fatal("new version rejected", err)
				}
			}
		})
	}
}
func TestCompatibilityRequiresUsableDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, parameter string
		valid           bool
	}{
		{"zero", "type: integer, required: true, minimum: 0, default: 0", true},
		{"false", "type: boolean, required: true, default: false", true},
		{"below minimum", "type: integer, required: true, minimum: 1, default: 0", false},
		{"wrong type", `type: boolean, required: true, default: "false"`, false},
		{"fraction", "type: integer, required: true, default: 0.5", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := testFiles(t), testFiles(t)
			s := strings.Replace(string(after[recordFile].Data), "parameters:", "parameters:\n    added: {"+tc.parameter+"}", 1)
			for _, version := range []string{"v1", "v2"} {
				after[recordFile].Data = []byte(strings.Replace(s, "version: v1", "version: "+version, 1))
				err := CheckCompatibility(before, after)
				if tc.valid && err != nil || !tc.valid && (err == nil || !strings.Contains(err.Error(), "spec.parameters.added.default")) {
					t.Errorf("version %s: expected valid=%t, got %v", version, tc.valid, err)
				}
			}
		})
	}
}

func TestContractRecommendation(t *testing.T) {
	source := testFiles(t)
	row := strings.Replace(string(source[recordFile].Data), "  name:", "  recommended: true\n  name:", 1)
	source[recordFile].Data = []byte(row)
	dir, err := Load(source, testRegistry())
	if err != nil || !dir.Search(Query{})[0].Metadata.Recommended {
		t.Fatal("recommendation dropped", err)
	}
	source["capabilities/next.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(row, "version: v1", "version: v2", 1))}
	if _, err := Load(source, testRegistry()); err == nil || !strings.Contains(err.Error(), "duplicate recommendation") {
		t.Fatal(err)
	}
}
