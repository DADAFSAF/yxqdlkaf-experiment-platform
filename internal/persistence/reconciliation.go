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
	Run       string    `json:"run_id"`
	Operation string    `json:"operation_id"`
	ID        string    `json:"reconcile_id"`
	State     string    `json:"state"`
	Deadline  time.Time `json:"deadline"`
	Gap       string    `json:"gap,omitempty"`
}

func lookupReview(ctx context.Context, q queryRower, run, id string) (ReviewResult, error) {
	result := ReviewResult{Run: run, ID: id}
	// An accepted key without its event is a storage inconsistency, not an
	// unknown Run. Keep it distinguishable from a genuinely absent review.
	err := q.QueryRowContext(ctx, `SELECT req.operation_id,latest.payload->>'state',
    (latest.payload->>'deadline')::timestamptz,COALESCE(latest.payload->>'gap','')
 FROM (
    SELECT run_id,reconcile_id,min(operation_id) AS operation_id,
           count(DISTINCT operation_id)=1 AS consistent
    FROM requests WHERE operation='reconcile' AND run_id=$1 AND reconcile_id=$2
    GROUP BY run_id,reconcile_id
 ) req
 LEFT JOIN LATERAL (
    SELECT payload FROM run_events
    WHERE run_id=req.run_id AND kind IN ('review_accepted','review_finished')
      AND payload->>'reconcile_id'=req.reconcile_id
    ORDER BY seq DESC LIMIT 1
 ) latest ON req.consistent AND latest.payload->>'operation_id'=req.operation_id`, run, id).Scan(&result.Operation, &result.State, &result.Deadline, &result.Gap)
	// Match the original UTC receipt even when the database driver scans in local time.
	result.Deadline = result.Deadline.UTC()
	return result, err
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
	var closed, anomaly bool
	var raw []byte
	var observed time.Time
	err = tx.QueryRowContext(ctx, `SELECT e.payload->>'digest',e.payload->'fact',e.observed_at,a.step_key,a.attempt_id,r.status,
 `+releasedRunSQL+`, `+pendingCaseSQL+`
 FROM run_events e JOIN attempts a USING(run_id,attempt_id,step_key) JOIN runs r USING(run_id)
 CROSS JOIN LATERAL (`+attemptFactsSQL+`) f
 WHERE NOT f.identity_conflict AND e.run_id=$1 AND a.operation_id=$2 AND e.seq=$3 AND e.kind='execution_receipt_recorded'
 AND e.payload->>'digest' IS NOT NULL AND e.observed_at BETWEEN r.accepted_at AND statement_timestamp()`, run, b.Operation, b.Seq).Scan(&fact, &raw, &observed, &step, &attempt, &status, &closed, &anomaly)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrReviewEvidence
	}
	if err != nil {
		return result, err
	}
	if _, ok := verifiedReceipt(raw, fact, observed); !ok {
		return result, ErrReviewEvidence
	}
	err = tx.QueryRowContext(ctx, `SELECT e.payload->>'reconcile_id' FROM run_events e WHERE e.run_id=$1 AND e.kind='review_accepted' AND e.payload->>'operation_id'=$2 AND
 (e.payload->>'fact'=$3 OR (e.payload->>'state'='pending' AND NOT EXISTS(SELECT FROM run_events f WHERE f.run_id=$1 AND f.kind='review_finished' AND f.payload->>'reconcile_id'=e.payload->>'reconcile_id')))
 ORDER BY (e.payload->>'fact'=$3) DESC,e.seq DESC LIMIT 1`, run, b.Operation, fact).Scan(&id)
	if err == nil {
		result, err = acceptedReview(ctx, tx, run, id, b.Operation)
		if err != nil {
			return result, err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		result = ReviewResult{Run: run, ID: newRecordID(), Operation: b.Operation, State: "pending", Deadline: time.Now().UTC().Add(12 * time.Second).Truncate(time.Microsecond)}
		if closed {
			result.State = "already_closed"
		} else if !anomaly && status != "needs_review" {
			if terminalRunStatus(status) {
				return ReviewResult{}, ErrReleaseUnconfirmed
			}
			return ReviewResult{}, ErrReviewEvidence
		}
	} else {
		return result, err
	}
	req := newRecordID()
	_, err = tx.ExecContext(ctx, `INSERT INTO requests(request_id,source,operation,idem_key,request_digest,run_id,operation_id,reconcile_id,accepted_at)
 VALUES($1,'api','reconcile',$2,$3,$4,$5,$6,statement_timestamp())`, req, key, digest, run, b.Operation, result.ID)
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'review_accepted',now(),now(),
 jsonb_build_object('operation_id',$4::text,'reconcile_id',$5::text,'state',$6::text,'deadline',$7::timestamptz,'fact',$8::text,'receipt_seq',$9::bigint,'note',$10::text,'gap',$11::text),$12
 FROM run_events WHERE run_id=$1`, run, step, attempt, b.Operation, result.ID, result.State, result.Deadline, fact, b.Seq, b.Note, result.Gap, req)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// OutstandingReviews restores the original budget after process restart.
func (r Runs) OutstandingReviews(ctx context.Context) ([]ReviewResult, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT DISTINCT e.run_id,e.payload->>'operation_id',e.payload->>'reconcile_id',(e.payload->>'deadline')::timestamptz
 FROM run_events e WHERE e.kind='review_accepted' AND e.payload->>'state'='pending'
 AND NOT EXISTS(SELECT FROM run_events f WHERE f.run_id=e.run_id AND f.kind='review_finished' AND f.payload->>'reconcile_id'=e.payload->>'reconcile_id')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ReviewResult
	for rows.Next() {
		var v ReviewResult
		if err := rows.Scan(&v.Run, &v.Operation, &v.ID, &v.Deadline); err != nil {
			return nil, err
		}
		v.Deadline = v.Deadline.UTC()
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
	if prior.Operation != v.Operation || !prior.Deadline.Equal(v.Deadline) || (v.State != "confirmed" && v.State != "needs_review") {
		return errors.New("review completion does not match accepted operation, deadline or outcome")
	}
	if prior.State != "pending" {
		if prior.State == v.State && prior.Gap == v.Gap {
			return nil
		}
		return errors.New("review outcome already recorded")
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
