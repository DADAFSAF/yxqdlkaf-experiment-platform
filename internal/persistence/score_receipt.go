package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Match the exact redacted version sent to the scorer against a preceding,
// committed original. A late replacement must not rebind a published score.
func bindScoreReceipt(check *evaluation.RecordCheck, run string, raw []byte, previous []evaluation.RemoteObservation) bool {
	var src contract.ScoreEvidence
	if json.Unmarshal(raw, &src) != nil || src.Run != run || src.Step != check.ScoreFor || src.Attempt == "" || src.Task == "" || src.Records.Status != "available" || src.Records.Digest == "" {
		return false
	}
	matched := false
	for _, task := range previous {
		if task.Step != src.Step || task.AttemptID != src.Attempt {
			continue
		}
		if matched || !task.MatchesAttempt(src.Step, src.Attempt) || task.RemoteID() != src.Task ||
			task.Status != "succeeded" || task.LocalErrorCode != "" || task.Facts == nil ||
			!reflect.DeepEqual(task.Facts.Records, &src.Records) {
			return false
		}
		matched = true
	}
	if matched {
		check.SourceAttempt, check.SourceDigest = src.Attempt, src.Records.Digest
	}
	return matched
}

func (r Runs) validateScoringSource(ctx context.Context, intent contract.OperationIntent) error {
	var binding planner.ExecutionBinding
	if err := json.Unmarshal(intent.Binding, &binding); err != nil {
		return ErrReceiptConflict
	}
	if binding.ScoreFrom == nil {
		return nil
	}
	var request struct {
		Body struct {
			Evidence json.RawMessage `json:"score_evidence"`
		} `json:"body"`
	}
	var source contract.ScoreEvidence
	if json.Unmarshal(intent.Payload, &request) != nil || json.Unmarshal(request.Body.Evidence, &source) != nil ||
		binding.ScoreFrom.Output != "records" || source.Run != intent.RunID || source.Step != binding.ScoreFrom.Step ||
		source.Step == intent.StepKey || source.Attempt == "" || source.Attempt == intent.AttemptID ||
		intent.ModelReservation == nil || intent.ModelReservation.First != intent.StepKey || intent.ModelReservation.Scores != source.Step {
		return ErrReceiptConflict
	}
	var raw []byte
	err := r.DB.QueryRowContext(ctx, `
		SELECT payload->'result' FROM (
			SELECT payload, count(*) OVER () AS candidates FROM run_events
			WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND kind='step_finished'
		) AS original
		WHERE candidates=1 AND payload->>'status'='succeeded'`, source.Run, source.Step, source.Attempt).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrReceiptConflict
		}
		return err
	}
	var result trafficStepFact
	if json.Unmarshal(raw, &result) != nil || result.Skipped || result.FailureCode != "" || result.Remote == nil {
		return ErrReceiptConflict
	}
	task := *result.Remote
	if !task.MatchesAttempt(source.Step, source.Attempt) {
		return ErrReceiptConflict
	}
	task.AttemptID = source.Attempt
	check := evaluation.RecordCheck{ScoreFor: binding.ScoreFrom.Step}
	if !bindScoreReceipt(&check, intent.RunID, request.Body.Evidence, []evaluation.RemoteObservation{task}) {
		return ErrReceiptConflict
	}
	return nil
}

func recordModelUsage(total *evaluation.ModelUsage, role *evaluation.ModelCallUsage, facts *contract.RemoteFacts, ceiling int64) {
	if facts == nil || facts.ModelCalls == nil || *facts.ModelCalls < 0 || *facts.ModelCalls > ceiling {
		total.Held += ceiling
		total.UnmeasuredTasks++
		role.Held += ceiling
		role.Unmeasured++
		return
	}
	used := *facts.ModelCalls
	total.Confirmed += used
	total.MeasuredTasks++
	role.Confirmed += used
	role.Measured++
}

// Scoring that never crossed the launch boundary cannot have a tool error.
func scoringUnavailable(result trafficStepFact, attempt, status string) string {
	if result.Skipped {
		return result.FailureCode
	}
	if attempt == "" || status == "not_dispatched" {
		return "scoring_not_dispatched"
	}
	return "scoring_call_failed"
}
