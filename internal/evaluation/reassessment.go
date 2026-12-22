package evaluation

import "errors"

const (
	MinimumFlowsRule    = "http-recording-min-v1"
	RequiredRecordsRule = "harness-required-records-v1"
)

var ErrInvalidRule = errors.New("requested rule does not match the original evidence contract")

// Reassessment may change the local criterion, never the original output binding.
type Reassessment struct {
	Rule         string   `json:"rule_version"`
	MinimumFlows *int64   `json:"minimum_flows,omitempty"`
	Required     []string `json:"required"`
}

func (request Reassessment) Apply(original string, input *Result) error {
	switch request.Rule {
	case original:
		if request.MinimumFlows != nil || request.Required != nil {
			return ErrInvalidRule
		}
	case MinimumFlowsRule:
		if original != RecordingRule || request.MinimumFlows == nil || *request.MinimumFlows < 1 || request.Required != nil {
			return ErrInvalidRule
		}
		input.MinimumFlows = request.MinimumFlows
	case RequiredRecordsRule:
		if original != HarnessRule || request.MinimumFlows != nil || len(input.Assertions) == 0 {
			return ErrInvalidRule
		}
		first := input.Assertions[0].Rule
		for i := range input.Assertions {
			rule := input.Assertions[i].Rule
			rule.Required = request.Required
			if !rule.Valid() || rule.Version != first.Version || rule.SourceField != first.SourceField || rule.Schema != first.Schema || rule.Field != first.Field {
				return ErrInvalidRule
			}
		}
		for i := range input.Assertions {
			input.Assertions[i].Rule.Required = append([]string(nil), request.Required...)
		}
	default:
		return ErrInvalidRule
	}
	return nil
}
