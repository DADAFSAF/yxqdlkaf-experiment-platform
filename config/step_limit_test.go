package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreviewStepLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.json")
	for value, valid := range map[string]bool{"0": false, "1": false, "2": true, "8": true, "9": false} {
		if err := os.WriteFile(path, []byte(`{"max_active_steps":`+value+"}"), 0600); err != nil {
			t.Fatal(err)
		}
		settings, err := ReadPreviewSettings(path)
		if (err == nil) != valid || valid && settings.MaxActiveSteps == nil {
			t.Fatalf("value %s: %v", value, err)
		}
	}
}
