package transport

import (
	"errors"
	"os"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestProjectFileValidation(t *testing.T) {
	script := sampleRoutes{kind: contract.Ref{ID: "project-script", Version: "v1"}, suffix: ".py"}
	template := sampleRoutes{kind: contract.Ref{ID: "parameter-template", Version: "v1"}, suffix: ".json"}
	for _, name := range []string{"job.py", "load.js", "check.sh"} {
		if !script.validSuffix(name) || template.validSuffix(name) {
			t.Errorf("invalid classification %s", name)
		}
	}
	if script.validSuffix("a.json") || script.validSuffix("a.py.txt") || !template.validSuffix("a.json") {
		t.Fatal("wrong file classification")
	}
	const valid = "{\n  \"users\": 10\n}\n"
	for _, body := range []string{"[]", "null", "{\"a\":{\"k\":1,\"k\":2}}", "{}{}", "\x00", "\xff", valid} {
		f, err := os.CreateTemp(t.TempDir(), "template")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		got, err := parameterTemplate(t.Context(), f)
		f.Close()
		if body == valid {
			if err != nil || string(got) != body {
				t.Fatalf("lost template bytes %q: %v", got, err)
			}
		} else if !errors.Is(err, artifact.ErrInvalidSample) {
			t.Errorf("accepted invalid template %q: %v", body, err)
		}
	}
}
