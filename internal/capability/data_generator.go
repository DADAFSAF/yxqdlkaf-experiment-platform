package capability

import (
	"encoding/json"
	"errors"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"strings"
)

const GeneratorImplementation = "project-jsonl-generator"

var GeneratorRef = contract.Ref{ID: "data.generate", Version: "v1"}

// GeneratorIntent describes one project script invocation and expected batch.
type GeneratorIntent struct {
	Rows     int    `json:"rows"`
	KeyField string `json:"key_field"`
}

func ReadGeneratorIntent(payload []byte) (GeneratorIntent, error) {
	var i GeneratorIntent
	if json.Unmarshal(payload, &i) != nil || i.Rows < 1 || i.Rows > ComparisonInputMaxRows || strings.TrimSpace(i.KeyField) == "" || len(i.KeyField) > 128 {
		return GeneratorIntent{}, errors.New("generator requires bounded rows and a JSON key field")
	}
	return i, nil
}
