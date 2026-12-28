package capability

import (
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var HTTPTaskRef = contract.Ref{ID: "task.http.execute", Version: "v1"}

const HTTPTaskAdapter = "http-task"
const HTTPTaskExecutor = "task-http"

// HTTPTaskIntent pins the wire parameters. The original operation key is
// materialized exactly once, before the intent and request spec are persisted.
type HTTPTaskIntent struct {
	Path string         `json:"path"`
	Key  string         `json:"key"`
	Body map[string]any `json:"body"`
}

func BindTaskScore(payload json.RawMessage, evidence contract.ScoreEvidence) ([]byte, error) {
	var spec HTTPTaskIntent
	if json.Unmarshal(payload, &spec) != nil || spec.Body == nil {
		return nil, errors.New("invalid scorer payload")
	}
	if _, exists := spec.Body["score_evidence"]; exists {
		return nil, errors.New("score evidence already bound")
	}
	spec.Body["score_evidence"] = evidence
	return json.Marshal(spec)
}

func IdentifyHTTPTask(op *contract.OperationIntent) error {
	var spec HTTPTaskIntent
	if json.Unmarshal(op.Payload, &spec) != nil || spec.Body == nil || spec.Key == "" || op.OperationID == "" {
		return errors.New("missing HTTP task request")
	}
	if _, exists := spec.Body[spec.Key]; exists {
		return errors.New("HTTP task key already bound")
	}
	op.ExternalKey = op.OperationID
	spec.Body[spec.Key] = op.ExternalKey
	b, err := json.Marshal(spec)
	if err == nil {
		op.Payload = b
	}
	return err
}
