package persistence

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// A cursor must belong to the same filtered set as the rows it bounds.
const scenarioHistoryScope = `($1='' OR v.project_id=$1)
   AND ($2='' OR strpos(lower(v.definition->>'name'),lower($2))>0)`

// History uses the last visible version as a stable boundary even when a
// different session appends new versions between page reads.
func (s Scenarios) History(ctx context.Context, q scenario.HistoryFilter) (scenario.HistoryPage, error) {
	page := scenario.HistoryPage{Items: []scenario.Summary{}}
	if q.Limit < 1 || q.Limit > 100 {
		return page, errors.New("invalid scenario history limit")
	}
	var cutoff time.Time
	var before scenario.Ref
	if q.Before != nil {
		before = *q.Before
		err := s.DB.QueryRowContext(ctx, `
 SELECT v.created_at FROM scenario_versions v
 WHERE `+scenarioHistoryScope+` AND v.scenario_id=$3 AND v.version=$4`,
			q.ProjectID, q.Text, before.ID, before.Version).Scan(&cutoff)
		if err != nil {
			return page, fmt.Errorf("read scenario page boundary: %w", err)
		}
	}
	rows, err := s.DB.QueryContext(ctx, `
 SELECT v.scenario_id,v.version,v.project_id,v.definition->>'name',
        jsonb_array_length(v.definition->'steps'),v.created_at,
        NOT EXISTS(SELECT 1 FROM scenario_versions n
                   WHERE n.scenario_id=v.scenario_id AND n.base_version=v.version)
 FROM scenario_versions v
 WHERE `+scenarioHistoryScope+`
   AND ($3='' OR (v.created_at,v.scenario_id,v.version)<($4,$3,$5))
 ORDER BY v.created_at DESC,v.scenario_id DESC,v.version DESC LIMIT $6`,
		q.ProjectID, q.Text, before.ID, cutoff, before.Version, q.Limit+1)
	if err != nil {
		return page, fmt.Errorf("list scenario versions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == q.Limit {
			last := page.Items[len(page.Items)-1].Ref
			page.Next = &last
			break
		}
		var item scenario.Summary
		if err := rows.Scan(&item.Ref.ID, &item.Ref.Version, &item.ProjectID, &item.Name, &item.StepCount, &item.CreatedAt, &item.Current); err != nil {
			return page, fmt.Errorf("read scenario summary: %w", err)
		}
		item.CreatedAt = item.CreatedAt.UTC()
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
