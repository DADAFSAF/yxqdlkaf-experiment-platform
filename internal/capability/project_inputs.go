package capability

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ProjectInputs accepts only pinned uploaded versions, never output aliases.
func ProjectInputs(step scenario.Step) (script, template contract.Ref, err error) {
	for slot, source := range step.Inputs {
		if slot == "sample" && step.Capability == HTTPLoadRef {
			continue
		}
		if source.Artifact == nil || !source.Artifact.Valid() || source.Step != "" || source.Output != "" || source.Coverage != nil {
			return contract.Ref{}, contract.Ref{}, &scenario.FieldError{Field: "inputs." + slot, Detail: "exact project file version required"}
		}
		switch slot {
		case "script":
			script = *source.Artifact
		case "template":
			template = *source.Artifact
		default:
			return contract.Ref{}, contract.Ref{}, &scenario.FieldError{Field: "inputs." + slot, Detail: "unknown project input"}
		}
	}
	return script, template, nil
}
