package contract

import "time"

// ObservationBinding pins the read-only protocol, not the observed tool.
type ObservationBinding struct {
	Source   Ref    `json:"source"`
	Scope    string `json:"scope"`
	Digest   string `json:"digest"`
	Provider Ref    `json:"provider"`
	Executor Ref    `json:"executor"`
	BudgetMS int64  `json:"budget_ms"`
}

type CollectCall struct {
	Action   Action             `json:"action"`
	ID       string             `json:"operation_id"`
	Request  string             `json:"request_id"`
	Binding  ObservationBinding `json:"binding"`
	Run      string             `json:"run_id"`
	Step     string             `json:"step_key"`
	Attempt  string             `json:"attempt_id"`
	Original string             `json:"observed_operation_id"`
	Start    time.Time          `json:"window_start"`
	End      time.Time          `json:"window_end"`
	Deadline time.Time          `json:"deadline"`
}

// Observation contains only source-supplied evidence. A count of zero is valid.
type Observation struct {
	Source   string    `json:"source_id"`
	Version  string    `json:"source_version"`
	Scope    string    `json:"scope"`
	Run      string    `json:"run_id"`
	Step     string    `json:"step_key"`
	Attempt  string    `json:"attempt_id"`
	Original string    `json:"observed_operation_id"`
	Start    time.Time `json:"window_start"`
	End      time.Time `json:"window_end"`
	Count    *int64    `json:"request_count"`
}

func (o Observation) Matches(c CollectCall) bool {
	return o.Source == c.Binding.Source.ID && o.Version == c.Binding.Source.Version && o.Scope == c.Binding.Scope && o.Run == c.Run && o.Step == c.Step && o.Attempt == c.Attempt && o.Original == c.Original && o.Start.Equal(c.Start) && o.End.Equal(c.End) && o.Count != nil && *o.Count >= 0 && *o.Count <= 1<<53-1
}

type CounterWindow struct {
	Source  string    `json:"source_id"`
	Version string    `json:"source_version"`
	Start   time.Time `json:"window_start"`
	End     time.Time `json:"window_end"`
}

type CollectReceipt struct {
	Missing     *CounterWindow `json:"missing_window,omitempty"`
	ID          string         `json:"operation_id"`
	Request     string         `json:"request_id"`
	Read        bool           `json:"read"`
	Observation *Observation   `json:"observation,omitempty"`
	Gap         string         `json:"gap,omitempty"`
}
