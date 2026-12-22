package scenario

import (
	"context"
	"time"
)

// HistoryFilter selects immutable versions in descending creation order.
type HistoryFilter struct {
	ProjectID string
	Text      string
	Before    *Ref
	Limit     int
}

// Summary omits configuration values. Exact reads still validate the stored digest.
type Summary struct {
	Ref       Ref       `json:"ref"`
	ProjectID string    `json:"project_id"`
	Name      string    `json:"name"`
	StepCount int       `json:"step_count"`
	Current   bool      `json:"current"`
	CreatedAt time.Time `json:"created_at"`
}

type HistoryPage struct {
	Items []Summary `json:"items"`
	Next  *Ref      `json:"next,omitempty"`
}

type HistoryReader interface {
	History(context.Context, HistoryFilter) (HistoryPage, error)
}
