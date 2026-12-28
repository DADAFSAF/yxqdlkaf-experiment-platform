package capability

import (
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// BindReplayInput resolves current-run samples without replacing a frozen file version.
func BindReplayInput(raw json.RawMessage, inputs map[string]contract.Ref) ([]byte, error) {
	var replay HTTPReplayIntent
	if err := json.Unmarshal(raw, &replay); err != nil {
		return nil, err
	}
	ref := inputs["sample"]
	// Scope is a verified prerequisite recorded with the operation. Only a
	// capture can become the executable mitmdump input.
	if len(inputs) != 1 && (len(inputs) != 2 || !inputs["scope"].Valid()) || !ref.Valid() || replay.Sample != nil && *replay.Sample != ref {
		return nil, errors.New("replay requires the original sample version")
	}
	replay.Sample = &ref
	return json.Marshal(replay)
}
