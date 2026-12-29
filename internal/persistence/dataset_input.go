package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// DatasetInput resolves the durable input selected by Runtime, never the latest
// publication. The producer attempt and version must match the eligibility event.
func (s ArtifactIndex) DatasetInput(ctx context.Context, use artifact.BoundUse, producer string) (contract.Ref, error) {
	if use.Slot != "dataset" || use.Kind != capability.ComparisonInputRef || producer == "" || producer == use.StepKey {
		return contract.Ref{}, artifact.ErrUnavailable
	}
	// Staging can wait behind another consumer. Recheck the original start
	// and Runtime's persisted stop/deadline in the same snapshot as the file.
	var ref contract.Ref
	err := s.DB.QueryRowContext(ctx, `
 SELECT f.file_id,f.version::text
 FROM artifact_uses u JOIN attempts a USING(run_id,step_key,attempt_id)
 JOIN runs r ON r.run_id=u.run_id
 JOIN artifacts f ON f.artifact_id=u.artifact_id
 JOIN run_events e ON e.run_id=u.run_id AND e.step_key=u.step_key AND e.kind='step_schedulable'
 WHERE u.run_id=$1 AND u.step_key=$2 AND u.attempt_id=$3 AND a.operation_id=$4
 AND r.status IN ('accepted','running') AND NOT r.stop_requested AND r.finished_at IS NULL
 AND a.operation_type='start' AND a.status='intent_recorded' AND a.external_handle IS NULL
 AND a.deadline_at>statement_timestamp()
 AND a.intent->'intent' @> jsonb_build_object('run_id',a.run_id,'step_key',a.step_key,
     'attempt_id',a.attempt_id,'operation_id',a.operation_id,'action','start')
 AND u.input_slot='dataset' AND u.released_at IS NULL AND a.intent#>>'{intent,payload,dataset_step}'=$5
 AND f.producer_run=u.run_id AND f.producer_step=$5 AND f.producer_output='dataset'
 AND f.kind='comparison-jsonl' AND f.schema_version='v1' AND f.availability='available'
 AND e.payload->'prerequisites' @> jsonb_build_array(jsonb_build_object(
     'step_key',f.producer_step,'attempt_id',f.producer_attempt,'condition','output',
     'input','dataset','output','dataset','file',jsonb_build_object('id',f.file_id,'version',f.version::text)))
 AND a.intent->'inputs' @> jsonb_build_array(jsonb_build_object(
     'slot','dataset','ref',jsonb_build_object('id',f.file_id,'version',f.version::text),
     'body',jsonb_build_object('Key',f.body_key,'SHA256',f.sha256,'SizeBytes',f.size_bytes)))`,
		use.RunID, use.StepKey, use.AttemptID, use.OperationID, producer).Scan(&ref.ID, &ref.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return contract.Ref{}, artifact.ErrUnavailable
	}
	if err != nil {
		return contract.Ref{}, fmt.Errorf("resolve committed dataset input: %w", err)
	}
	return ref, nil
}
