package capability

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestBindReplayInput(t *testing.T) {
	ref := contract.Ref{ID: "capture", Version: "v1"}
	changed := contract.Ref{ID: "capture", Version: "v2"}
	for _, frozen := range []*contract.Ref{nil, &ref} {
		raw, err := json.Marshal(HTTPReplayIntent{Endpoint: "target", Sample: frozen})
		if err != nil {
			t.Fatal(err)
		}
		payload, err := BindReplayInput(raw, map[string]contract.Ref{"sample": ref})
		var got HTTPReplayIntent
		if err != nil || json.Unmarshal(payload, &got) != nil || got.Endpoint != "target" || got.Sample == nil || *got.Sample != ref {
			t.Fatalf("invalid sample %s %v", payload, err)
		}
		for _, inputs := range []map[string]contract.Ref{nil, {"sample": {}}, {"sample": ref, "extra": ref}, {"sample": changed}} {
			if _, err := BindReplayInput(payload, inputs); err == nil {
				t.Fatalf("accepted %v", inputs)
			}
		}
	}
}
