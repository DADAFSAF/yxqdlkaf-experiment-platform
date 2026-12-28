package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

var ErrInitialReportPending = errors.New("initial report has not been published")

// EvaluationView identifies one accepted evaluation even before publication.
type EvaluationView struct {
	ID      string `json:"evaluation_id"`
	RunID   string `json:"run_id"`
	Rule    string `json:"rule_version"`
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	Failure string `json:"failure_code,omitempty"`
}

func lookupReassessment(ctx context.Context, db queryRower, run, key, digest string) (EvaluationView, error) {
	var result EvaluationView
	var saved string
	var consistent bool
	err := db.QueryRowContext(ctx, `SELECT q.request_digest,e.evaluation_id,e.run_id,e.rule_version,e.state,
    COALESCE(r.version,''),COALESCE(e.failure_code,''),`+publicationSQL+` FROM requests q
    JOIN evaluations e ON e.run_id=q.run_id AND e.evaluation_id=q.request_id
    LEFT JOIN reports r ON r.run_id=e.run_id AND r.evaluation_id=e.evaluation_id
    WHERE q.run_id=$1 AND q.operation='reevaluate' AND q.idem_key=$2`, run, key).
		Scan(&saved, &result.ID, &result.RunID, &result.Rule, &result.State, &result.Version, &result.Failure, &consistent)
	if err == nil && saved != digest {
		return EvaluationView{}, ErrSubmissionConflict
	}
	if err == nil && !consistent {
		return EvaluationView{}, errPublication
	}
	return result, err
}

// Reassess serializes acceptance with receipt ingestion and report publication.
// The request and its job share a single immutable ID.
func (e Evaluations) Reassess(ctx context.Context, run, key string, request evaluation.Reassessment) (EvaluationView, error) {
	var empty EvaluationView
	digest, err := auditDigest(request)
	if err != nil {
		return empty, err
	}
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id=$1 FOR UPDATE", run).Scan(&locked); err != nil {
		return empty, err
	}
	previous, err := lookupReassessment(ctx, tx, run, key, digest)
	if !errors.Is(err, sql.ErrNoRows) {
		return previous, err
	}
	var original string
	var raw, refs, originalBody []byte
	var seq int64
	var consistent bool
	err = tx.QueryRowContext(ctx, `SELECT e.rule_version,e.fixed_inputs,e.evidence_refs,r.body,
    COALESCE((SELECT max(seq) FROM run_events WHERE run_id=$1),0),`+publicationSQL+`
    FROM evaluations e LEFT JOIN reports r USING(run_id,evaluation_id)
    WHERE e.run_id=$1 AND e.initial AND e.state='completed'`, run).Scan(&original, &raw, &refs, &originalBody, &seq, &consistent)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, ErrInitialReportPending
	}
	if err != nil {
		return empty, err
	}
	if !consistent || seq < 1 {
		return empty, errPublication
	}
	published, err := decodeReport(originalBody)
	if err != nil {
		return empty, err
	}
	var ids []string
	if err := json.Unmarshal(refs, &ids); err != nil || ids == nil || !matchesFrozenEvidence(raw, ids, published) {
		return empty, errPublication
	}
	var input evaluation.Result
	if err = json.Unmarshal(raw, &input); err != nil {
		return empty, err
	}
	if err = request.Apply(original, &input); err != nil {
		return empty, err
	}
	input.ThroughSeq = seq
	// Rebuild availability for this acceptance, without appending to the initial snapshot.
	input.Pinned = nil
	if err = pinEvidence(ctx, tx, run, refs, published.Evidence, &input); err != nil {
		return empty, err
	}
	if err = includeLateRecords(ctx, tx, run, &input); err != nil {
		return empty, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return empty, err
	}
	id := "evaluation-" + newRecordID()
	_, err = tx.ExecContext(ctx, `INSERT INTO requests(request_id,source,operation,idem_key,request_digest,run_id,accepted_at)
    VALUES($1,'api','reevaluate',$2,$3,$4,statement_timestamp())`, id, key, digest, run)
	if err != nil {
		return empty, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,fixed_inputs,evidence_refs,created_at)
    VALUES($1,$2,$3,'pending',$4::jsonb,$5::jsonb,statement_timestamp())`, id, run, request.Rule, string(body), string(refs))
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		found, lookupErr := lookupReassessment(verify, e.DB, run, key, digest)
		if lookupErr != nil {
			return empty, errors.Join(ErrExecutionWriteUnknown, err, lookupErr)
		}
		return found, nil
	}
	return EvaluationView{ID: id, RunID: run, Rule: request.Rule, State: "pending"}, nil
}

func pinEvidence(ctx context.Context, tx *sql.Tx, run string, refs []byte, original []evaluation.EvidenceResult, input *evaluation.Result) error {
	rows, err := tx.QueryContext(ctx, `SELECT x.id,a.artifact_id IS NULL,
    COALESCE(a.availability,'missing'),COALESCE(a.retained,false),a.expires_at,owner.finished_at,owner.artifact_retention_ms,statement_timestamp()
    FROM jsonb_array_elements_text($2::jsonb) WITH ORDINALITY x(id,ord)
    LEFT JOIN evidence v ON v.run_id=$1 AND v.evidence_id=x.id
    JOIN evaluations first_eval ON first_eval.run_id=$1 AND first_eval.initial
    JOIN reports r ON r.run_id=first_eval.run_id AND r.evaluation_id=first_eval.evaluation_id AND r.version='v1'
    LEFT JOIN artifacts a ON a.artifact_id=v.artifact_id AND `+boundEvidenceSQL+` AND `+reportFileSQL+`
    LEFT JOIN runs owner ON owner.run_id=a.producer_run
    ORDER BY x.ord`, run, string(refs))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var item evaluation.EvidenceResult
		var indexed IndexedArtifact
		var expiry, finished sql.NullTime
		var retention sql.NullInt64
		var now time.Time
		if err := rows.Scan(&id, &item.BindingMissing, &indexed.Availability, &indexed.Retained, &expiry, &finished, &retention, &now); err != nil {
			return err
		}
		// Keep the published identity even if the current association is gone
		// or points at a different step or version.
		i := len(input.Pinned)
		if i >= len(original) || original[i].ID != id {
			return errPublication
		}
		item.Evidence = original[i].Evidence
		if err := indexed.resolveAvailability(now, expiry, finished, retention); err != nil {
			return err
		}
		item.Status = indexed.Availability
		if indexed.ExpiredForNewUse && item.Status == "available" {
			item.Status = "expired"
		}
		input.Pinned = append(input.Pinned, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(input.Pinned) != len(original) {
		return errPublication
	}
	return nil
}

// A later confirmed inspection may fill a gap for the exact original attempt.
// Never replace complete observations or import a different task's usage.
func includeLateRecords(ctx context.Context, tx *sql.Tx, run string, input *evaluation.Result) error {
	for i := range input.Remote {
		task := &input.Remote[i]
		if task.Facts != nil && task.Facts.Records != nil && task.Facts.Records.Status != "missing_output" {
			continue
		}
		// Legacy summaries can still be read, but cannot identify a new
		// observation without the frozen attempt and task.
		if task.AttemptID == "" || task.RemoteID() == "" {
			continue
		}
		var raw []byte
		var digest, callDigest string
		var observed time.Time
		err := tx.QueryRowContext(ctx, `SELECT e.payload->'fact', COALESCE(e.payload->>'digest',''),e.observed_at,COALESCE(c.payload->>'digest','')
        FROM run_events e JOIN run_events f USING(run_id,step_key,attempt_id)
        JOIN attempts a USING(run_id,step_key,attempt_id)
        JOIN run_events c ON c.run_id=e.run_id AND c.step_key=e.step_key AND c.attempt_id=e.attempt_id
          AND c.kind='execution_call_recorded' AND c.internal_request_id=e.internal_request_id AND c.seq<e.seq
        WHERE e.run_id=$1 AND e.step_key=$2 AND e.seq<=$3 AND e.seq>f.seq AND f.kind='step_finished'
        AND e.attempt_id=$6 AND a.operation_type='start'`+validTaskStartSQL+`
        AND c.payload#>'{call,recovery_id}' IS NULL AND c.payload->'call' = e.payload#>'{fact,call}'
        AND c.payload->'call' @> jsonb_build_object('run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,
          'operation_id',a.operation_id,'provider',a.provider_ref,'executor',a.executor_ref,
          'binding_digest',a.binding_digest,'request_id',e.internal_request_id)
        AND e.payload#>>'{fact,result_id}'=e.result_id AND `+taskReleaseSQL+`
        AND e.payload #>> '{fact,call,handle}'=$4 AND (`+originalControlHandle+`)=$4
        AND e.payload #>> '{fact,snapshot,RemoteStatus}'=$5
        AND e.payload #>> '{fact,snapshot,RemoteFacts,records,status}' IN ('available','invalid_format')
        ORDER BY e.seq DESC LIMIT 1`, run, task.Step, input.ThroughSeq, task.RemoteID(), task.Status, task.AttemptID).Scan(&raw, &digest, &observed, &callDigest)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		fact, ok := verifiedReceipt(raw, digest, observed)
		if !ok || fact.Snapshot == nil || fact.Snapshot.RemoteFacts == nil {
			continue
		}
		registered, err := auditDigest(fact.Call)
		if err != nil {
			return err
		}
		if registered != callDigest {
			continue
		}
		if task.Facts == nil {
			task.Facts = &contract.RemoteFacts{}
		}
		task.Facts.Records = fact.Snapshot.RemoteFacts.Records
	}
	return nil
}

func (e Evaluations) ListEvaluations(ctx context.Context, run string) ([]EvaluationView, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT COALESCE(e.evaluation_id,''),COALESCE(e.rule_version,''),COALESCE(e.state,''),COALESCE(r.version,''),COALESCE(e.failure_code,''),`+publicationSQL+`
    FROM runs u LEFT JOIN evaluations e USING(run_id) LEFT JOIN reports r USING(run_id,evaluation_id)
    WHERE u.run_id=$1 ORDER BY e.created_at,e.evaluation_id`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []EvaluationView{}
	exists := false
	for rows.Next() {
		exists = true
		item := EvaluationView{RunID: run}
		var consistent bool
		if err = rows.Scan(&item.ID, &item.Rule, &item.State, &item.Version, &item.Failure, &consistent); err != nil {
			return nil, err
		}
		if !consistent {
			return nil, errPublication
		}
		if item.ID != "" {
			items = append(items, item)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !exists {
		return nil, sql.ErrNoRows
	}
	return items, nil
}
