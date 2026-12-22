package config

import "errors"

// ExecutorSlots separates ordinary calls from observation and stop traffic.
// Pointers distinguish omitted limits from an explicitly disabled stop lane.
type ExecutorSlots struct {
	Start   *uint16 `json:"start,omitempty"`
	Inspect *uint16 `json:"inspect,omitempty"`
	Stop    *uint16 `json:"stop,omitempty"`
}

// Limits returns positive capacities for the three independent lanes.
func (s ExecutorSlots) Limits() (start, inspect, stop int, err error) {
	limit := func(n *uint16) int {
		if n == nil {
			return 1
		}
		return int(*n)
	}
	start, inspect, stop = limit(s.Start), limit(s.Inspect), limit(s.Stop)
	if start == 0 || inspect == 0 || stop == 0 {
		return 0, 0, 0, errors.New("executor start, inspect and stop capacities must be positive")
	}
	return start, inspect, stop, nil
}
