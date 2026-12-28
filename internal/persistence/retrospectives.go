package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

type Retrospectives struct{ DB *sql.DB }

// Store the server-resolved identities alongside the ordered references.
// Older revisions contain only the reference fields.
type reviewPublication struct {
	retrospective.Reference
	EvaluationID string `json:"evaluation_id"`
	Rule         string `json:"rule_version"`
}

func (s Retrospectives) Save(ctx context.Context, d retrospective.Draft) (retrospective.Revision, error) {
	var empty retrospective.Revision
	version, err := d.NextVersion()
	if err != nil {
		return empty, err
	}
	if d.ID == "" {
		d.ID = newRecordID()
	}
	body, err := json.Marshal(d.Notes)
	if err != nil {
		return empty, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	if d.Base != "" {
		if err := lockReview(ctx, tx, d.ID); err != nil {
			return empty, err
		}
		if err := checkReviewBase(ctx, tx, d.ID, d.Base); err != nil {
			return empty, err
		}
	}
	revision := retrospective.Revision{Draft: d, Version: version}
	err = tx.QueryRowContext(ctx, `INSERT INTO retrospectives(retrospective_id,version,source_ref,body,created_at)
    SELECT $1,$2,jsonb_build_object('source',$3::text,'base_version',$4::text),$5::jsonb,statement_timestamp()
    WHERE $4='' OR EXISTS(SELECT 1 FROM retrospectives WHERE retrospective_id=$1 AND version=$4)
    ON CONFLICT DO NOTHING RETURNING created_at`, d.ID, version, d.Source, d.Base, string(body)).Scan(&revision.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, retrospective.ErrConflict
	}
	if err != nil {
		return empty, err
	}
	order := make([]reviewPublication, len(d.Reports))
	for i, ref := range d.Reports {
		order[i].Reference = ref
		var validBody bool
		var reportBody []byte
		err := tx.QueryRowContext(ctx, `WITH published AS (
            SELECT r.report_id,r.version,r.body,r.evaluation_id,e.rule_version,`+publicationSQL+` AS valid
            FROM reports r JOIN evaluations e USING(run_id,evaluation_id)
            WHERE r.run_id=$3 AND r.report_id=$4 AND r.version=$5 FOR SHARE OF r,e
        ), attached AS (
            INSERT INTO retrospective_reports(retrospective_id,retrospective_version,report_id,report_version)
            SELECT $1,$2,report_id,version FROM published WHERE valid RETURNING 1
        )
        SELECT EXISTS(SELECT 1 FROM attached),body,evaluation_id,rule_version FROM published`, d.ID, version, ref.RunID, ref.ReportID, ref.Version).Scan(&validBody, &reportBody, &order[i].EvaluationID, &order[i].Rule)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, retrospective.ErrReference
		}
		if err != nil {
			return empty, err
		}
		if !validBody || order[i].EvaluationID == "" || order[i].Rule == "" {
			return empty, errPublication
		}
		if _, err := decodeReport(reportBody); err != nil {
			return empty, err
		}
	}
	raw, err := json.Marshal(order)
	if err != nil {
		return empty, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE retrospectives SET source_ref=jsonb_set(source_ref,'{report_order}',$3::jsonb)
 WHERE retrospective_id=$1 AND version=$2`, d.ID, version, string(raw)); err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	return revision, nil
}

// Load resolves the full revision and every original report in one snapshot.
// Left joins keep broken references visible: scanning a missing required report
// fails the read instead of treating the revision as absent or exporting a subset.
func (s Retrospectives) Load(ctx context.Context, id, version string) (retrospective.Revision, []retrospective.Report, error) {
	rev := retrospective.Revision{Draft: retrospective.Draft{ID: id}, Version: version}
	rows, err := s.DB.QueryContext(ctx, `SELECT t.created_at,t.source_ref->>'source',t.source_ref->>'base_version',t.body,t.source_ref ? 'deleted_at',t.source_ref->'report_order',
    r.run_id,r.report_id,r.version,r.evaluation_id,e.rule_version,r.body,`+publicationSQL+`
    FROM retrospectives t LEFT JOIN retrospective_reports x ON x.retrospective_id=t.retrospective_id AND x.retrospective_version=t.version
    LEFT JOIN reports r ON r.report_id=x.report_id AND r.version=x.report_version
    LEFT JOIN evaluations e USING(run_id,evaluation_id)
    WHERE t.retrospective_id=$1 AND t.version=$2 ORDER BY r.run_id,r.report_id,r.version`, id, version)
	if err != nil {
		return rev, nil, err
	}
	defer rows.Close()
	var reports []retrospective.Report
	var order []reviewPublication
	for rows.Next() {
		var notes, body, rawOrder []byte
		var report retrospective.Report
		var consistent bool
		if err := rows.Scan(&rev.CreatedAt, &rev.Source, &rev.Base, &notes, &rev.Deleted, &rawOrder, &report.RunID, &report.ReportID, &report.Version, &report.EvaluationID, &report.Rule, &body, &consistent); err != nil {
			return rev, nil, err
		}
		if !consistent {
			return rev, nil, errPublication
		}
		if len(reports) == 0 {
			if rawOrder != nil {
				if err := json.Unmarshal(rawOrder, &order); err != nil || len(order) == 0 {
					return rev, nil, errors.New("invalid retrospective report order")
				}
			}
			if err := json.Unmarshal(notes, &rev.Notes); err != nil {
				return rev, nil, err
			}
		}
		report.Result, err = decodeReport(body)
		if err != nil {
			return rev, nil, err
		}
		reports = append(reports, report)
	}
	if err := rows.Err(); err != nil {
		return rev, nil, err
	}
	if len(reports) == 0 {
		return rev, nil, sql.ErrNoRows
	}
	// Older revisions have no order metadata. Retain their original SQL order.
	if order != nil {
		byRef := make(map[retrospective.Reference]retrospective.Report, len(reports))
		for _, report := range reports {
			byRef[report.Reference] = report
		}
		if len(order) != len(reports) {
			return rev, nil, errors.New("incomplete retrospective report set")
		}
		for i, saved := range order {
			ref := saved.Reference
			report, ok := byRef[ref]
			if !ok {
				return rev, nil, errors.New("retrospective report reference mismatch")
			}
			if (saved.EvaluationID != "" || saved.Rule != "") && (saved.EvaluationID != report.EvaluationID || saved.Rule != report.Rule) {
				return rev, nil, errPublication
			}
			reports[i] = report
			delete(byRef, ref)
		}
	}
	for _, report := range reports {
		rev.Reports = append(rev.Reports, report.Reference)
	}
	return rev, reports, nil
}
