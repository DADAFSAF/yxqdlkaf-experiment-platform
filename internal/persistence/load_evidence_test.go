package persistence

import (
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestStoredLoadSample(t *testing.T) {
	c := capability.LoadControls{WindowMS: 500, MaxAgeMS: 700, MinStartsPerSecond: 5, StopErrorBPS: 1000}
	i := capability.HTTPLoadIntent{Metric: "endpoint_request_starts", Source: contract.Ref{ID: "load", Version: "1"}, Controls: c}
	start := time.Unix(0, 100)
	val := func(n int64) *int64 { return &n }
	sample := loadSample{Start: start, End: start.Add(500 * time.Millisecond), Source: i.Source, Operation: "original", Metric: i.Metric,
		Covered: true, Starts: val(3), Dropped: val(0), Responses: val(10), Failed: val(0)}
	if !sample.qualifies(i, "original", sample.End.Truncate(time.Microsecond)) {
		t.Fatal("lost PostgreSQL sub-microsecond precision")
	}
	if sample.qualifies(i, "other", sample.End) || sample.qualifies(i, "original", sample.End.Add(700*time.Millisecond)) {
		t.Fatal("wrong operation or stale observation")
	}
	for name, change := range map[string]func(*loadSample){
		"wrong source":          func(s *loadSample) { s.Source.Version = "2" },
		"wrong metric":          func(s *loadSample) { s.Metric = "responses" },
		"missing counter":       func(s *loadSample) { s.Failed = nil },
		"uncovered":             func(s *loadSample) { s.Covered = false },
		"short":                 func(s *loadSample) { s.Start = s.Start.Add(time.Millisecond) },
		"below rounded minimum": func(s *loadSample) { s.Starts = val(2) },
		"dropped":               func(s *loadSample) { s.Dropped = val(1) },
		"at stop threshold":     func(s *loadSample) { s.Failed = val(1) },
		"impossible count":      func(s *loadSample) { s.Responses = val(-1) },
	} {
		t.Run(name, func(t *testing.T) {
			s := sample
			change(&s)
			if s.qualifies(i, "original", s.End) {
				t.Fatal("disputed sample accepted")
			}
		})
	}
}
