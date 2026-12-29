package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// StoreIntent saves the original start intent, the exact input uses and a timeline
// event in the same transaction. Runtime grants execution permission separately.
func (r Runs) StoreIntent(ctx context.Context, intent contract.OperationIntent, inputs []artifact.ProtectedInput) error {
	digest, body, err := encodeIntent(intent, inputs)
	if err != nil {
		return err
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin execution intent: %w", err)
	}
	defer tx.Rollback()

	var runID string
	if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id = $1 FOR UPDATE", intent.RunID).Scan(&runID); err != nil {
		return fmt.Errorf("lock intent event stream: %w", err)
	}
	if err := checkOrdinaryStart(ctx, tx, runID); err != nil {
		return err
	}
	if err := insertIntent(ctx, tx, intent, digest, body, string(intent.Action)); err != nil {
		return err
	}
	for _, input := range inputs {
		if err := insertInputUse(ctx, tx, intent, input); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO run_events (run_id, seq, step_key, attempt_id, kind, occurred_at, observed_at, payload)
		SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'start_intent_recorded',$4,$4,
			jsonb_strip_nulls(jsonb_build_object('operation_id',$5::text,'intent_digest',$6::text,
                'model_reservation',$7::jsonb #> '{intent,model_reservation}'))
		FROM run_events WHERE run_id = $1`, intent.RunID, intent.StepKey, intent.AttemptID, intent.RecordedAt, intent.OperationID, digest, string(body))
	if err != nil {
		return fmt.Errorf("append intent event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit start intent: %w: %w", contract.ErrIntentCommitUnknown, err)
	}
	return nil
}

func insertIntent(ctx context.Context, tx *sql.Tx, intent contract.OperationIntent, digest string, body []byte, operationType string) error {
	provider, err := json.Marshal(intent.Provider)
	if err != nil {
		return fmt.Errorf("encode intent provider: %w", err)
	}
	executor, err := json.Marshal(intent.Executor)
	if err != nil {
		return fmt.Errorf("encode intent executor: %w", err)
	}
	var spec, specDigest string
	if intent.ExternalKey != "" {
		spec = string(intent.Payload)
		digest, err := auditDigest(intent.Payload)
		if err != nil {
			return fmt.Errorf("digest original remote request: %w", err)
		}
		specDigest = digest
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO attempts (attempt_id,run_id,step_key,operation_type,attempt_no,operation_id,provider_ref,executor_ref,
			binding,binding_digest,status,deadline_at,intent,intent_digest,external_idem_key,request_spec,request_spec_digest)
		VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb,$9::jsonb,$10,'intent_recorded',$11,$12::jsonb,$13,
			NULLIF($14,''),NULLIF($15,'')::jsonb,NULLIF($16,''))`,
		intent.AttemptID, intent.RunID, intent.StepKey, operationType, intent.AttemptNo, intent.OperationID, string(provider),
		string(executor), string(intent.Binding), intent.BindingDigest, intent.Deadline, string(body), digest,
		intent.ExternalKey, spec, specDigest)
	if err != nil {
		return fmt.Errorf("insert original start attempt: %w", err)
	}
	return nil
}

// $1 is the consuming Run, f the exact artifact version. A historical output
// inherits its producing Run's project. An upload must have its own owner.
const inputProjectSQL = `EXISTS (
	SELECT 1 FROM runs consumer JOIN plans cp ON cp.plan_id=consumer.plan_id
	WHERE consumer.run_id=$1 AND cp.project_id=CASE
		WHEN f.upload_key IS NOT NULL THEN f.upload_project_id
		ELSE (SELECT pp.project_id FROM runs producer JOIN plans pp ON pp.plan_id=producer.plan_id
		      WHERE producer.run_id=f.producer_run)
	END
)`

func insertInputUse(ctx context.Context, tx *sql.Tx, intent contract.OperationIntent, input artifact.ProtectedInput) error {
	var id string
	err := tx.QueryRowContext(ctx, `
		INSERT INTO artifact_uses (run_id,step_key,attempt_id,input_slot,artifact_id,bound_at)
		SELECT $1,$2,$3,$4,artifact_id,$5 FROM artifacts f
		WHERE file_id=$6 AND version=$7 AND body_key=$8 AND sha256=$9 AND size_bytes=$10 AND availability='available'
			AND `+inputProjectSQL+`
		RETURNING artifact_id`, intent.RunID, intent.StepKey, intent.AttemptID, input.Slot, intent.RecordedAt,
		input.Ref.ID, input.Ref.Version, input.Body.Key, input.Body.SHA256, input.Body.SizeBytes).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = artifact.ErrUnavailable
	}
	if err != nil {
		return fmt.Errorf("record artifact use for slot %q: %w", input.Slot, err)
	}
	return nil
}

// ConfirmIntent verifies that the original operation and all exact uses were
// committed and remain active. It does not create or reopen an Attempt.
func (r Runs) ConfirmIntent(ctx context.Context, intent contract.OperationIntent, inputs []artifact.ProtectedInput) error {
	expected, _, err := encodeIntent(intent, inputs)
	if err != nil {
		return err
	}
	rows, err := r.DB.QueryContext(ctx, `
		SELECT a.intent_digest, COALESCE(u.input_slot,''), COALESCE(f.file_id,''), COALESCE(f.version,0),
			COALESCE(f.body_key,''), COALESCE(f.sha256,''), COALESCE(f.size_bytes,0), u.released_at IS NOT NULL
		FROM attempts a LEFT JOIN artifact_uses u ON u.run_id=a.run_id AND u.step_key=a.step_key AND u.attempt_id=a.attempt_id
		LEFT JOIN artifacts f ON f.artifact_id=u.artifact_id AND `+inputProjectSQL+`
		WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4 AND a.status='intent_recorded'
		ORDER BY u.input_slot COLLATE "C"`, intent.RunID, intent.StepKey, intent.AttemptID, intent.OperationID)
	if err != nil {
		return fmt.Errorf("read committed start intent: %w", err)
	}
	defer rows.Close()

	found := false
	actual := make([]artifact.ProtectedInput, 0, len(inputs))
	for rows.Next() {
		found = true
		var digest string
		var input artifact.ProtectedInput
		var version int64
		var released bool
		if err := rows.Scan(&digest, &input.Slot, &input.Ref.ID, &version, &input.Body.Key, &input.Body.SHA256, &input.Body.SizeBytes, &released); err != nil {
			return fmt.Errorf("decode committed start intent: %w", err)
		}
		if digest != expected || released {
			return errors.New("persisted operation digest or artifact use changed")
		}
		if input.Slot != "" {
			input.Ref.Version = fmt.Sprint(version)
			actual = append(actual, input)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read committed input uses: %w", err)
	}
	want := orderedInputs(inputs)
	if !found || !slices.Equal(actual, want) {
		return errors.New("original intent or exact active input uses could not be confirmed")
	}
	return nil
}

func encodeIntent(intent contract.OperationIntent, inputs []artifact.ProtectedInput) (string, []byte, error) {
	if intent.RunID == "" || intent.StepKey == "" || intent.AttemptID == "" || intent.OperationID == "" || intent.AttemptNo <= 0 ||
		intent.Action != contract.ActionStart || !intent.Provider.Valid() || !intent.Executor.Valid() ||
		!json.Valid(intent.Binding) || !json.Valid(intent.Payload) || intent.RecordedAt.IsZero() || !intent.Deadline.After(intent.RecordedAt) {
		return "", nil, errors.New("invalid original start intent")
	}
	payload, err := json.Marshal(struct {
		Intent contract.OperationIntent  `json:"intent"`
		Inputs []artifact.ProtectedInput `json:"inputs,omitempty"`
	}{intent, orderedInputs(inputs)})
	if err != nil {
		return "", nil, fmt.Errorf("encode original intent: %w", err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), payload, nil
}

func orderedInputs(inputs []artifact.ProtectedInput) []artifact.ProtectedInput {
	result := slices.Clone(inputs)
	slices.SortFunc(result, func(a, b artifact.ProtectedInput) int {
		switch {
		case a.Slot < b.Slot:
			return -1
		case a.Slot > b.Slot:
			return 1
		default:
			return 0
		}
	})
	return result
}

// The caller holds the Run lock. Independent cleanup must never be routed
// through the ordinary start ledger, even under a new request ID.
func checkOrdinaryStart(ctx context.Context, tx *sql.Tx, runID string) error {
	var closing bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attempts WHERE run_id=$1 AND operation_type='reset')", runID).Scan(&closing); err != nil {
		return err
	}
	if closing {
		return ErrResetPending
	}
	return nil
}
