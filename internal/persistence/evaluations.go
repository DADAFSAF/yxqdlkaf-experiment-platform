package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

// Evaluations persists independently processed evaluation and report records.
type Evaluations struct{ DB *sql.DB }

var _ evaluation.Repository = Evaluations{}

// The terminal proof pins the unique initial evaluation. A reassessment
// additionally requires its accepted request and a published initial report.
const evaluationReadySQL = releasedRunSQL + ` AND (e.initial OR EXISTS (
 SELECT 1 FROM requests q JOIN evaluations first_eval ON first_eval.run_id=q.run_id
 JOIN reports v1 ON v1.run_id=q.run_id AND v1.evaluation_id=first_eval.evaluation_id
 WHERE q.run_id=e.run_id AND q.request_id=e.evaluation_id AND q.operation='reevaluate'
 AND first_eval.initial AND first_eval.state='completed' AND v1.version='v1'))`

// PendingEvaluations returns a bounded set of terminal runs with unfinished evaluations.
func (e Evaluations) PendingEvaluations(ctx context.Context, limit int) ([]string, error) {
	rows, err := e.DB.QueryContext(ctx, `
		SELECT e.evaluation_id FROM evaluations e JOIN runs r ON r.run_id=e.run_id
		WHERE e.state IN ('pending','running') AND `+evaluationReadySQL+`
		ORDER BY e.created_at,e.evaluation_id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list unfinished evaluations: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// Begin increments the durable attempt counter, or marks an exhausted job failed.
func (e Evaluations) Begin(ctx context.Context, id string, limit int) (evaluation.Job, bool, error) {
	var job evaluation.Job
	var evidence []byte
	var state string
	err := e.DB.QueryRowContext(ctx, `
		UPDATE evaluations e SET
			state=CASE WHEN recovery_attempts >= $2 THEN 'failed' ELSE 'running' END,
			failure_code=CASE WHEN recovery_attempts >= $2 THEN COALESCE(failure_code,'evaluation_attempts_exhausted') ELSE failure_code END,
			recovery_attempts=LEAST(recovery_attempts+1,$2)
		WHERE evaluation_id=$1 AND state IN ('pending','running')
			AND EXISTS (SELECT 1 FROM runs r WHERE r.run_id=e.run_id AND `+evaluationReadySQL+`)
		RETURNING evaluation_id,run_id,rule_version,fixed_inputs,evidence_refs,state`, id, limit).
		Scan(&job.ID, &job.RunID, &job.Rule, &job.FixedInputs, &evidence, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return evaluation.Job{}, false, nil
	}
	if err != nil {
		return evaluation.Job{}, false, fmt.Errorf("begin original evaluation: %w", err)
	}
	if state != "running" {
		return evaluation.Job{}, false, nil
	}
	if err := json.Unmarshal(evidence, &job.EvidenceIDs); err != nil {
		recordErr := e.RecordFailure(ctx, id, "invalid_fixed_evidence", limit)
		return evaluation.Job{}, false, errors.Join(err, recordErr)
	}
	return job, true, nil
}

// FindEvidence resolves a fixed evidence identity within the exact producing Run.
func (e Evaluations) FindEvidence(ctx context.Context, runID, id string) (evaluation.Evidence, error) {
	var result evaluation.Evidence
	var version int64
	err := e.DB.QueryRowContext(ctx, `
		SELECT v.evidence_id,COALESCE(v.step_key,''),a.file_id,a.version FROM evidence v JOIN artifacts a
			ON a.artifact_id=v.artifact_id AND `+boundEvidenceSQL+`
		WHERE v.run_id=$1 AND v.evidence_id=$2`, runID, id).Scan(&result.ID, &result.StepKey, &result.File.ID, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return evaluation.Evidence{}, artifact.ErrNotIndexed
	}
	if err != nil {
		return evaluation.Evidence{}, fmt.Errorf("read fixed recording evidence: %w", err)
	}
	result.File.Version = strconv.FormatInt(version, 10)
	return result, nil
}

// A missing body still has an evidence ID and a gap status. Dropping or
// replacing that ID would silently change the scope of the evaluation.
func matchesEvidenceList(ids []string, items []evaluation.EvidenceResult) bool {
	if len(ids) != len(items) {
		return false
	}
	for i, id := range ids {
		if id == "" || items[i].ID != id {
			return false
		}
	}
	return true
}

// Older initial jobs have only evidence IDs. New snapshots also bind the
// step, the file version and the event cutoff accepted for this evaluation.
func matchesFrozenEvidence(fixed []byte, ids []string, result evaluation.Result) bool {
	var input struct {
		Pinned     []evaluation.EvidenceResult `json:"evidence_snapshot"`
		ThroughSeq int64                       `json:"through_seq"`
	}
	if json.Unmarshal(fixed, &input) != nil || !matchesEvidenceList(ids, result.Evidence) ||
		input.ThroughSeq != result.ThroughSeq || !slices.Equal(input.Pinned, result.Pinned) {
		return false
	}
	if input.Pinned == nil && input.ThroughSeq == 0 {
		return true
	}
	if len(input.Pinned) != len(ids) {
		return false
	}
	for i, pin := range input.Pinned {
		item := result.Evidence[i]
		if !pin.ValidSnapshot() || pin.Evidence != item.Evidence || pin.BindingMissing != item.BindingMissing ||
			(pin.Status != "available" && pin.Status != item.Status) {
			return false
		}
	}
	return true
}

// Publish commits one immutable report and corresponding evaluation dimensions together.
func (e Evaluations) Publish(ctx context.Context, job evaluation.Job, result evaluation.Result) error {
	if !matchesFrozenEvidence(job.FixedInputs, job.EvidenceIDs, result) {
		return errPublication
	}
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if _, err := decodeReport(body); err != nil {
		return err
	}
	dimensions, err := json.Marshal(result.Dimensions)
	if err != nil {
		return err
	}
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize version allocation with other publications for this Run.
	var locked string
	if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id=$1 FOR UPDATE", job.RunID).Scan(&locked); err != nil {
		return err
	}
	refs, err := json.Marshal(job.EvidenceIDs)
	if err != nil {
		return err
	}
	var state string
	var sameInputs, consistent bool
	err = tx.QueryRowContext(ctx, `SELECT e.state,
		e.rule_version=$3 AND e.fixed_inputs=$4::jsonb AND e.evidence_refs=$5::jsonb,
		`+publicationSQL+`
		FROM evaluations e LEFT JOIN reports r USING(run_id,evaluation_id)
		WHERE e.evaluation_id=$1 AND e.run_id=$2 FOR UPDATE OF e`,
		job.ID, job.RunID, job.Rule, string(job.FixedInputs), string(refs)).Scan(&state, &sameInputs, &consistent)
	if err != nil {
		return fmt.Errorf("lock evaluation: %w", err)
	}
	if !sameInputs || !consistent {
		return errPublication
	}
	if state == "completed" {
		return nil
	}
	if state != "running" {
		return errors.New("evaluation is not eligible for publication")
	}
	// The worker computes outside the transaction. Recheck the original
	// admission and release facts after taking both publication locks.
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT `+evaluationReadySQL+`
		FROM evaluations e JOIN runs r USING(run_id) WHERE e.evaluation_id=$1`, job.ID).Scan(&ready); err != nil {
		return fmt.Errorf("verify evaluation handoff: %w", err)
	}
	if !ready {
		return errPublication
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO reports (report_id,version,run_id,evaluation_id,body,created_at)
		SELECT $1,'v'||(count(*)+1)::text,$2,$3,$4::jsonb,statement_timestamp() FROM reports WHERE run_id=$2`, job.RunID+"-report", job.RunID, job.ID, string(body))
	if err != nil {
		return fmt.Errorf("insert report version: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE evaluations SET state='completed',dimensions=$2::jsonb,failure_code=NULL WHERE evaluation_id=$1`, job.ID, string(dimensions))
	if err != nil {
		return fmt.Errorf("record completed evaluation: %w", err)
	}
	return commitExecutionWrite(tx)
}

// RecordFailure retains a bounded failure for the original evaluation.
func (e Evaluations) RecordFailure(ctx context.Context, id, code string, limit int) error {
	_, err := e.DB.ExecContext(ctx, `
		UPDATE evaluations SET failure_code=$2,state=CASE WHEN recovery_attempts >= $3 THEN 'failed' ELSE 'pending' END
		WHERE evaluation_id=$1 AND state='running'`, id, code, limit)
	if err != nil {
		return fmt.Errorf("record evaluation failure: %w", err)
	}
	return nil
}

// publicationSQL checks the atomic evaluation/report pair. A run may still
// have no initial evaluation. Never expose a report for an unfinished job.
const publicationSQL = `CASE WHEN e.state='completed' THEN
    r.evaluation_id IS NOT NULL AND r.version ~ '^v[1-9][0-9]*$'
    AND e.initial=(r.version='v1') AND jsonb_typeof(r.body)='object'
    ELSE r.evaluation_id IS NULL END`

var errPublication = errors.New("inconsistent evaluation and report publication")

// ReportView is the immutable report plus its persisted publication state.
type ReportView struct {
	Rule         string          `json:"rule_version,omitempty"`
	ID           string          `json:"report_id,omitempty"`
	Version      string          `json:"version,omitempty"`
	RunID        string          `json:"run_id"`
	EvaluationID string          `json:"evaluation_id,omitempty"`
	State        string          `json:"state"`
	FailureCode  string          `json:"failure_code,omitempty"`
	PublishedAt  *time.Time      `json:"published_at,omitempty"`
	Body         json.RawMessage `json:"result,omitempty"`
}

// FindReport reads the first or explicitly selected report without triggering work.
func (e Evaluations) FindReport(ctx context.Context, runID, version string) (ReportView, error) {
	result := ReportView{RunID: runID}
	var published sql.NullTime
	var consistent bool
	var body []byte
	err := e.DB.QueryRowContext(ctx, `
		SELECT COALESCE(e.rule_version,''),COALESCE(r.report_id,''),COALESCE(r.version,''),COALESCE(e.evaluation_id,''),
			COALESCE(e.state,'pending'),COALESCE(e.failure_code,''),r.created_at,r.body,`+publicationSQL+`
		FROM runs u LEFT JOIN evaluations e ON e.run_id=u.run_id AND ($2<>'' OR e.initial)
		LEFT JOIN reports r ON r.evaluation_id=e.evaluation_id AND r.run_id=u.run_id
		WHERE u.run_id=$1 AND ($2='' OR r.version=$2)`, runID, version).
		Scan(&result.Rule, &result.ID, &result.Version, &result.EvaluationID, &result.State, &result.FailureCode, &published, &body, &consistent)
	if err != nil {
		return ReportView{}, fmt.Errorf("read saved report: %w", err)
	}
	if !consistent {
		return ReportView{}, errPublication
	}
	if published.Valid {
		timestamp := published.Time.UTC()
		result.PublishedAt = &timestamp
	}
	if len(body) != 0 {
		if _, err := decodeReport(body); err != nil {
			return ReportView{}, err
		}
		result.Body = body
	}
	return result, nil
}

// decodeReport enforces the same dimension identity as Console. Inspect
// wire keys as well: Go accepts case aliases and decodes null strings as "".
func decodeReport(body []byte) (evaluation.Result, error) {
	var result evaluation.Result
	var fields map[string]json.RawMessage
	var rows []map[string]any
	if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields["dimensions"], &rows) != nil || rows == nil ||
		json.Unmarshal(body, &result) != nil || len(rows) != len(result.Dimensions) {
		return evaluation.Result{}, errPublication
	}
	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		d := result.Dimensions[i]
		if strings.TrimSpace(d.Name) == "" || strings.TrimSpace(d.Status) == "" || seen[d.Name] {
			return evaluation.Result{}, errPublication
		}
		seen[d.Name] = true
		if row["name"] != d.Name || row["status"] != d.Status {
			return evaluation.Result{}, errPublication
		}
		if reason, ok := row["reason"]; ok && reason != d.Reason || !ok && d.Reason != "" {
			return evaluation.Result{}, errPublication
		}
	}
	return result, nil
}
