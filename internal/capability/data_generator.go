package capability

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const GeneratorImplementation = "project-jsonl-generator"

var GeneratorRef = contract.Ref{ID: "data.generate", Version: "v1"}

// GeneratorIntent describes one project script invocation and expected batch.
type GeneratorIntent struct {
	DatasetStep string       `json:"dataset_step,omitempty"`
	Script      contract.Ref `json:"script,omitzero"`
	Template    contract.Ref `json:"template,omitzero"`
	Rows        int          `json:"rows"`
	KeyField    string       `json:"key_field"`
}

func ReadGeneratorIntent(payload []byte) (GeneratorIntent, error) {
	var i GeneratorIntent
	if json.Unmarshal(payload, &i) != nil || i.Rows < 1 || i.Rows > ComparisonInputMaxRows || strings.TrimSpace(i.KeyField) == "" || len(i.KeyField) > 128 {
		return GeneratorIntent{}, errors.New("generator requires bounded rows and a JSON key field")
	}
	for _, ref := range []contract.Ref{i.Script, i.Template} {
		if ref != (contract.Ref{}) && !ref.Valid() {
			return GeneratorIntent{}, errors.New("incomplete generator file reference")
		}
	}
	return i, nil
}

var ProjectScriptRef = contract.Ref{ID: "project-script", Version: "v1"}
var ParameterTemplateRef = contract.Ref{ID: "parameter-template", Version: "v1"}

// MatchesTemplate compares exactly the parameters accepted by data.generate.
// Templates never grant authority to change the target, executable or options.
func (i GeneratorIntent) MatchesTemplate(data []byte) bool {
	var fields map[string]json.RawMessage
	var rows int
	var key string
	return json.Unmarshal(data, &fields) == nil && len(fields) == 2 && json.Unmarshal(fields["rows"], &rows) == nil && json.Unmarshal(fields["keyField"], &key) == nil && rows == i.Rows && key == i.KeyField
}
