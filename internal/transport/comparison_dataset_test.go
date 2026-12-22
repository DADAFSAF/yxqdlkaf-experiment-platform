package transport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
)

func TestComparisonDatasetChecksJSONLinesAndPreservesBytes(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"complete", "{\"id\":9007199254740993,\"values\":[false,{\"field\":null}]}\r\n\r\n{\"id\":\"001\"}", true},
		{"duplicate_nested_key", `{"outer":{"id":1,"\u0069d":2}}`, false},
		{"truncated", `{"id":`, false},
		{"array", `[{"id":1}]`, false},
		{"multiple_objects_on_line", `{}{}`, false},
		{"empty", "\r\n \t", false},
		{"invalid_utf8", "{\"id\":\"\xff\"}", false},
		{"too_many_rows", strings.Repeat("{}\n", capability.ComparisonInputMaxRows+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "data.jsonl")
			if err := os.WriteFile(p, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := comparisonJSONL(t.Context(), f)
			if tc.valid && (err != nil || string(got) != tc.body) {
				t.Fatalf("valid bytes changed: %v", err)
			}
			if !tc.valid && !errors.Is(err, artifact.ErrInvalidSample) {
				t.Fatalf("invalid dataset accepted: %v", err)
			}
		})
	}
}
