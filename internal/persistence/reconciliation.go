package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ErrReviewEvidence indicates a receipt outside the submitted operation.
var ErrReviewEvidence = errors.New("receipt outside original operation")

// ErrReleaseUnconfirmed prevents a fresh receipt from acknowledging an incomplete terminal Run.
var ErrReleaseUnconfirmed = errors.New("original release unconfirmed")

// ReviewRequest refers only to an immutable normalized receipt from this Run.
type ReviewRequest struct {
	Operation string `json:"operation_id"`
	Seq       int64  `json:"receipt_seq"`
	Note      string `json:"note,omitempty"`
}
type ReviewResult struct {
	RecoveryID string    `json:"-"` // Internal post-terminal scope, never supplied by the caller.
	Run        string    `json:"run_id"`
	Operation  string    `json:"operation_id"`
	ID         string    `json:"reconcile_id"`
	State      string    `json:"state"`
	Deadline   time.Time `json:"deadline"`
	Gap        string    `json:"gap,omitempty"`
}

// Multiple entry keys may refer to the same review. Resolve its last
// outcome only if every key has its acceptance event and all events agree
// on the original operation and budget. Both lookup and restart use this
// projection, with "wanted" restricting the scan to the requested IDs.
// Before completion all keys are pending (or all already_closed). A key
// added afterwards must repeat the one recorded outcome, including its gap.
// Legacy keys inherit the case open at the FIRST acceptance, never a later key.
const reviewLedgerSQL = `
 FROM (
    SELECT run_id,reconcile_id,min(operation_id) AS operation_id,count(*) AS keys,min(accepted_at) AS first_at
    FROM requests JOIN wanted USING(run_id,reconcile_id)
    WHERE operation='reconcile' GROUP BY run_id,reconcile_id
 ) req
 LEFT JOIN LATERAL (
    SELECT COALESCE(max(e.seq) FILTER (WHERE e.kind='review_finished'),max(e.seq)) AS seq,
           jsonb_agg(DISTINCT e.payload->'deadline') AS deadlines,
           min(COALESCE(e.payload->>'recovery_id',prior.recovery_id,'')) FILTER (WHERE e.kind='review_accepted') AS recovery_id
    FROM run_events e LEFT JOIN requests k
      ON e.kind='review_accepted' AND k.request_id=e.internal_request_id AND k.operation='reconcile'
      AND k.run_id=req.run_id AND k.reconcile_id=req.reconcile_id AND k.operation_id=req.operation_id
    LEFT JOIN run_recovery_cases prior
      ON e.kind='review_accepted' AND NOT (e.payload ? 'recovery_id')
      AND prior.run_id=req.run_id AND prior.operation_id=req.operation_id
      AND prior.opened_at<=req.first_at AND (prior.closed_at IS NULL OR prior.closed_at>req.first_at)
    LEFT JOIN run_events done
      ON done.run_id=req.run_id AND done.kind='review_finished' AND done.payload->>'reconcile_id'=req.reconcile_id
    WHERE e.run_id=req.run_id AND e.kind IN ('review_accepted','review_finished')
      AND e.payload->>'reconcile_id'=req.reconcile_id
    HAVING count(DISTINCT k.request_id)=req.keys
      AND count(*) FILTER (WHERE e.kind='review_accepted')=req.keys
      AND bool_and(NOT (e.payload ? 'recovery_id') OR jsonb_typeof(e.payload->'recovery_id')='string')
      AND count(DISTINCT COALESCE(e.payload->>'recovery_id',prior.recovery_id,'')) FILTER (WHERE e.kind='review_accepted')=1
      AND bool_and((e.payload->>'operation_id' = req.operation_id) IS TRUE)
      AND min(e.seq) FILTER (WHERE e.kind='review_accepted')=min(e.seq)
      AND count(*) FILTER (WHERE e.kind='review_finished')<=1
      AND (max(done.seq) IS NOT NULL OR count(DISTINCT e.payload->>'state')=1)
      AND bool_and((CASE
        WHEN done.seq IS NULL THEN e.payload->>'state' IN ('pending','already_closed')
        WHEN e.seq<done.seq THEN e.payload->>'state'='pending'
        ELSE done.payload->>'state' IN ('confirmed','needs_review')
          AND e.payload->>'state'=done.payload->>'state'
          AND COALESCE(e.payload->>'gap','')=COALESCE(done.payload->>'gap','')
      END) IS TRUE)
 ) history ON true
 LEFT JOIN run_events latest ON latest.run_id=req.run_id AND latest.seq=history.seq`

// Decode per review so one damaged timestamp cannot stop the entire
// recovery scan. A change of UTC offset does not change the deadline.
func reviewDeadline(raw []byte) (time.Time, bool) {
	var deadlines []time.Time
	if json.Unmarshal(raw, &deadlines) != nil || len(deadlines) == 0 || deadlines[0].IsZero() {
		return time.Time{}, false
	}
	for _, other := range deadlines[1:] {
		if !other.Equal(deadlines[0]) {
			return time.Time{}, false
		}
	}
	return deadlines[0].UTC(), true
}

func lookupReview(ctx context.Context, q queryRower, run, id string) (ReviewResult, error) {
	result := ReviewResult{Run: run, ID: id}
	// An accepted key without its event is a storage inconsistency, not an
	// unknown Run. Keep it distinguishable from a genuinely absent review.
	var raw []byte
	err := q.QueryRowContext(ctx, `WITH wanted AS (SELECT $1::text AS run_id,$2::text AS reconcile_id)
 SELECT req.operation_id,latest.payload->>'state',history.deadlines,COALESCE(latest.payload->>'gap',''),history.recovery_id`+reviewLedgerSQL, run, id).Scan(&result.Operation, &result.State, &raw, &result.Gap, &result.RecoveryID)
	if err != nil {
		return ReviewResult{}, err
	}
	deadline, ok := reviewDeadline(raw)
	if !ok {
		return ReviewResult{}, errors.New("inconsistent review deadline")
	}
	result.Deadline = deadline
	return result, nil
}
func (r Runs) Review(ctx context.Context, run, id string) (ReviewResult, error) {
	return lookupReview(ctx, r.DB, run, id)
}

func acceptedReview(ctx context.Context, tx *sql.Tx, run, id, operation string) (ReviewResult, error) {
	result, err := lookupReview(ctx, tx, run, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && result.Operation != operation) {
		return ReviewResult{}, errors.New("inconsistent review request binding")
	}
	return result, err
}

// Validate the selected fact using the same representation as RecordReceipt.
// PostgreSQL stores timestamps at microsecond precision, unlike the JSON fact.
func verifiedReceipt(raw []byte, digest string, observed time.Time) (contract.ReceiptFact, bool) {
	var fact contract.ReceiptFact
	if json.Unmarshal(raw, &fact) != nil || validateReceipt(fact) != nil || !fact.ObservedAt.Truncate(time.Microsecond).Equal(observed) {
		return contract.ReceiptFact{}, false
	}
	fact = canonicalReceipt(fact)
	actual, err := auditDigest(fact)
	return fact, err == nil && actual == digest
}

// Preserve the full audit digests, including transport result IDs. For
// replay only, match identical observations of the same recorded call.
// Order rounds by their first committed acceptance. A late alias cannot
// displace the current round, and only the chosen round needs its budget parsed.
const priorReviewSQL = `WITH equivalent AS (
 SELECT payload->>'digest' AS digest FROM run_events
 WHERE run_id=$1 AND kind='execution_receipt_recorded' AND internal_request_id=$3
 AND (payload->'fact')-'result_id' = $4::jsonb-'result_id'
), candidates AS (
 SELECT e.payload, min(e.seq) OVER (PARTITION BY e.payload->>'reconcile_id') AS first_seq,
        EXISTS(SELECT FROM equivalent WHERE digest=e.payload->>'fact') AS same_fact
 FROM run_events e WHERE e.run_id=$1 AND e.kind='review_accepted' AND e.payload->>'operation_id'=$2
)
 SELECT payload->>'reconcile_id',same_fact FROM candidates c
 WHERE same_fact OR (payload->>'state'='pending' AND NOT EXISTS(
   SELECT FROM run_events f WHERE f.run_id=$1 AND f.kind='review_finished'
   AND f.payload->>'reconcile_id'=c.payload->>'reconcile_id'))
 ORDER BY same_fact DESC,first_seq DESC LIMIT 1`

// AcceptReview serializes evidence admission with receipt writes, including lost-response lookup.
func (r Runs) AcceptReview(ctx context.Context, run, key string, b ReviewRequest) (ReviewResult, error) {
	var result ReviewResult
	digest, err := auditDigest(b)
	if err != nil {
		return result, err
	}
	tx, err := r.beginExecutionWrite(ctx, run)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var saved, id string
	err = tx.QueryRowContext(ctx, `SELECT request_digest,reconcile_id FROM requests WHERE run_id=$1 AND operation='reconcile' AND operation_id=$2 AND idem_key=$3`, run, b.Operation, key).Scan(&saved, &id)
	if err == nil {
		if saved != digest {
			return result, ErrSubmissionConflict
		}
		return acceptedReview(ctx, tx, run, id, b.Operation)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	var fact, step, attempt, status string
	var closed bool
	var recoveryID string
	var raw []byte
	var observed time.Time
	err = tx.QueryRowContext(ctx, `SELECT e.payload->>'digest',e.payload->'fact',e.observed_at,a.step_key,a.attempt_id,r.status,
 `+originalReleaseSQL+`, COALESCE((SELECT k.recovery_id FROM run_recovery_cases k WHERE k.run_id=a.run_id AND k.operation_id=a.operation_id AND k.closed_at IS NULL),'')
 FROM run_events e JOIN attempts a USING(run_id,attempt_id,step_key) JOIN runs r USING(run_id)
 CROSS JOIN LATERAL (`+attemptFactsSQL+`) f
 WHERE NOT f.identity_conflict AND e.run_id=$1 AND a.operation_id=$2 AND e.seq=$3 AND e.kind='execution_receipt_recorded'
 AND e.payload->>'digest' IS NOT NULL AND e.observed_at BETWEEN r.accepted_at AND statement_timestamp()`, run, b.Operation, b.Seq).Scan(&fact, &raw, &observed, &step, &attempt, &status, &closed, &recoveryID)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrReviewEvidence
	}
	if err != nil {
		return result, err
	}
	receipt, ok := verifiedReceipt(raw, fact, observed)
	if !ok {
		return result, ErrReviewEvidence
	}
	// Decoding into ReceiptFact can drop unknown fields. Verify the complete
	// stored JSON and the preceding call before associating a new review key.
	if err := confirmReceiptIn(ctx, tx, receipt); err != nil {
		if errors.Is(err, ErrReceiptMissing) || errors.Is(err, ErrReceiptConflict) {
			return result, ErrReviewEvidence
		}
		return result, err
	}
	// The worker may not have recorded expiry yet. The same fact always
	// replays its own result. A new fact can only join a live budget.
	var sameFact bool
	err = tx.QueryRowContext(ctx, priorReviewSQL, run, b.Operation, receipt.Call.RequestID, string(raw)).Scan(&id, &sameFact)
	if err == nil {
		result, err = acceptedReview(ctx, tx, run, id, b.Operation)
		if err != nil {
			return result, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if result.ID == "" || (!sameFact && (result.RecoveryID != recoveryID || !time.Now().Before(result.Deadline))) {
		result = ReviewResult{Run: run, RecoveryID: recoveryID, ID: newRecordID(), Operation: b.Operation, State: "pending", Deadline: time.Now().UTC().Add(12 * time.Second).Truncate(time.Microsecond)}
		if closed && recoveryID == "" {
			result.State = "already_closed"
		} else if recoveryID == "" && status != "needs_review" {
			if terminalRunStatus(status) {
				return ReviewResult{}, ErrReleaseUnconfirmed
			}
			return ReviewResult{}, ErrReviewEvidence
		}
	}
	req := newRecordID()
	_, err = tx.ExecContext(ctx, `INSERT INTO requests(request_id,source,operation,idem_key,request_digest,run_id,operation_id,reconcile_id,accepted_at)
 VALUES($1,'api','reconcile',$2,$3,$4,$5,$6,statement_timestamp())`, req, key, digest, run, b.Operation, result.ID)
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'review_accepted',now(),now(),
 jsonb_build_object('operation_id',$4::text,'reconcile_id',$5::text,'state',$6::text,'deadline',$7::timestamptz,'fact',$8::text,'receipt_seq',$9::bigint,'note',$10::text,'gap',$11::text,'recovery_id',$13::text),$12
 FROM run_events WHERE run_id=$1`, run, step, attempt, b.Operation, result.ID, result.State, result.Deadline, fact, b.Seq, b.Note, result.Gap, req, result.RecoveryID)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// OutstandingReviews restores the original budget after process restart.
func (r Runs) OutstandingReviews(ctx context.Context) ([]ReviewResult, error) {
	rows, err := r.DB.QueryContext(ctx, `WITH wanted AS (
 SELECT DISTINCT e.run_id,e.payload->>'reconcile_id' AS reconcile_id
 FROM run_events e WHERE e.kind='review_accepted' AND e.payload->>'state'='pending'
 AND NOT EXISTS(SELECT FROM run_events f WHERE f.run_id=e.run_id AND f.kind='review_finished' AND f.payload->>'reconcile_id'=e.payload->>'reconcile_id')
 )
 SELECT req.run_id,req.operation_id,req.reconcile_id,history.deadlines,history.recovery_id`+reviewLedgerSQL+`
 WHERE latest.payload->>'state'='pending'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ReviewResult
	for rows.Next() {
		var v ReviewResult
		var raw []byte
		if err := rows.Scan(&v.Run, &v.Operation, &v.ID, &raw, &v.RecoveryID); err != nil {
			return nil, err
		}
		deadline, ok := reviewDeadline(raw)
		if !ok {
			continue
		}
		v.Deadline = deadline
		items = append(items, v)
	}
	return items, rows.Err()
}

func (r Runs) FinishReview(ctx context.Context, v ReviewResult) error {
	tx, err := r.beginExecutionWrite(ctx, v.Run)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prior, err := lookupReview(ctx, tx, v.Run, v.ID)
	if err != nil {
		return err
	}
	if prior.Operation != v.Operation || prior.RecoveryID != v.RecoveryID || !prior.Deadline.Equal(v.Deadline) || (v.State != "confirmed" && v.State != "needs_review") {
		return errors.New("review completion does not match accepted operation, recovery case, deadline or outcome")
	}
	if prior.State != "pending" {
		if prior.State == v.State && prior.Gap == v.Gap {
			return nil
		}
		return errors.New("review outcome already recorded")
	}
	if v.State == "confirmed" {
		// The worker's snapshot predates this Run lock. Recheck the original
		// release here. A later incident owns a separate target hold.
		var closed bool
		if v.RecoveryID == "" {
			err = tx.QueryRowContext(ctx, "SELECT COALESCE(("+originalReleaseSQL+"),false) FROM runs r WHERE r.run_id=$1", v.Run).Scan(&closed)
		} else {
			closed, err = taskCaseClosed(ctx, tx, v)
		}
		if err != nil {
			return err
		}
		if !closed {
			return ErrReleaseUnconfirmed
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,'review_finished',now(),now(),jsonb_build_object('operation_id',$2::text,'reconcile_id',$3::text,'state',$4::text,'deadline',$5::timestamptz,'gap',$6::text)
 FROM run_events WHERE run_id=$1`, v.Run, v.Operation, v.ID, v.State, v.Deadline, v.Gap)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (r Runs) MarkReview(ctx context.Context, run string) error {
	_, err := r.DB.ExecContext(ctx, "UPDATE runs SET status='needs_review' WHERE run_id=$1 AND finished_at IS NULL AND status IN ('accepted','running')", run)
	return err
}
