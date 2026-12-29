package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// StepBasis links a Runtime decision to its immutable source event in this Run.
type StepBasis struct {
	Shortfall   *contract.DatasetShortfall `json:"coverage_gap,omitempty"`
	Coverage    *contract.DatasetCoverage  `json:"coverage,omitempty"`
	Step        string                     `json:"step_key"`
	Condition   string                     `json:"condition"`
	Status      string                     `json:"status"`
	EventSeq    int64                      `json:"event_seq"`
	AttemptID   string                     `json:"attempt_id,omitempty"`
	FailureCode string                     `json:"error_code,omitempty"`
	EvidenceID  string                     `json:"evidence_id,omitempty"`
	Input       string                     `json:"input,omitempty"`
	Output      string                     `json:"output,omitempty"`
	File        *contract.Ref              `json:"file,omitempty"`
}

// resolveBasis never substitutes the latest state for an earlier ready event.
// It runs under the same Run lock as the decision event.
func resolveBasis(ctx context.Context, tx *sql.Tx, run string, b StepBasis) (StepBasis, error) {
	kind := "step_finished"
	if (b.Condition == "when_ready" || b.Condition == "while_running") && b.Status == "ready" {
		kind = "step_ready"
	}
	var status, attempt, failure, output string
	var file contract.Ref
	var coverage []byte
	err := tx.QueryRowContext(ctx, `SELECT e.seq,COALESCE(e.attempt_id,''),COALESCE(e.payload->>'status',''),
 COALESCE(e.payload#>>'{result,failure_code}',''),COALESCE(v.evidence_id,''),
 COALESCE(v.source_ref->>'output',''),COALESCE(a.file_id,''),COALESCE(a.version::text,''),e.payload#>'{result,dataset_coverage}'
 FROM run_events e
 LEFT JOIN evidence v ON v.run_id=e.run_id AND v.step_key=e.step_key AND v.attempt_id=e.attempt_id
 AND v.evidence_id=e.payload#>>'{result,evidence_id}'
 LEFT JOIN artifacts a ON a.artifact_id=v.artifact_id AND `+producedEvidenceSQL+`
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.kind=$3`, run, b.Step, kind).Scan(&b.EventSeq, &attempt, &status, &failure, &b.EvidenceID, &output, &file.ID, &file.Version, &coverage)
	if err != nil {
		return StepBasis{}, fmt.Errorf("resolve prerequisite %s: %w", b.Step, err)
	}
	if kind == "step_ready" {
		b.AttemptID = attempt
		status = "ready"
	}
	if status != b.Status || attempt != b.AttemptID || failure != b.FailureCode ||
		b.File != nil && (file != *b.File || output != b.Output || b.EvidenceID == "") {
		return StepBasis{}, ErrReceiptConflict
	}
	if b.Coverage != nil {
		var stored contract.DatasetCoverage
		if json.Unmarshal(coverage, &stored) != nil || stored.Requested != b.Coverage.Requested || stored.Reported != b.Coverage.Reported ||
			stored.Verified != b.Coverage.Verified || !slices.Equal(stored.Keys, b.Coverage.Keys) {
			return StepBasis{}, ErrReceiptConflict
		}
	}
	return b, nil
}

func encodePrerequisites(ctx context.Context, tx *sql.Tx, run string, items []StepBasis) (string, error) {
	resolved := make([]StepBasis, len(items))
	for i, item := range items {
		b, err := resolveBasis(ctx, tx, run, item)
		if err != nil {
			return "", err
		}
		resolved[i] = b
	}
	data, err := json.Marshal(resolved)
	return string(data), err
}
