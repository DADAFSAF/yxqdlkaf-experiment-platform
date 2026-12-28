package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const maxK6Line = 64 << 10

// LoadStream belongs to one process. It only publishes closed windows.
// Queue overflow, corrupt records and late changes to sealed windows disable
// this stream. The pipe still drains so the child can stop normally.
type LoadStream struct {
	origin   contract.LoadOrigin
	width    time.Duration
	since    time.Time
	now      func() time.Time
	windows  chan contract.LoadObservation
	done     chan struct{}
	once     sync.Once
	err      error
	line     []byte
	current  contract.LoadObservation
	lastTick time.Time
	next     contract.LoadObservation
}

func newLoadStream(origin contract.LoadOrigin, since time.Time, width time.Duration) *LoadStream {
	return &LoadStream{origin: origin, width: width, since: since, now: time.Now, windows: make(chan contract.LoadObservation, 32), done: make(chan struct{})}
}

// Windows carries evidence. Done permanently invalidates live use, including buffered evidence.
func (s *LoadStream) Windows() <-chan contract.LoadObservation { return s.windows }

// Done closes on process exit or a loss of measurement integrity.
func (s *LoadStream) Done() <-chan struct{} { return s.done }

// Err reports the reason for loss of the stream after Done closes.
func (s *LoadStream) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

func (s *LoadStream) finish(err error) {
	s.once.Do(func() { s.err = err; close(s.done) })
}

type k6Pipe struct{ *LoadStream }

func (p k6Pipe) Close() error {
	var err error
	if len(p.line) != 0 {
		err = errors.New("incomplete k6 metric record")
	}
	p.finish(err)
	return p.Err()
}

func (p k6Pipe) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		select {
		case <-p.done:
			return n, nil
		default:
		}
		part, rest, complete := bytes.Cut(b, []byte{'\n'})
		if len(part)+len(p.line) > maxK6Line {
			p.finish(errors.New("k6 metric line too long"))
			break
		}
		p.line = append(p.line, part...)
		if !complete {
			break
		}
		if err := p.point(p.line); err != nil {
			p.finish(err)
			break
		}
		p.line = p.line[:0]
		b = rest
	}
	return n, nil
}

// k6Fields rejects case aliases of protocol keys without restricting custom tags.
func k6Fields(raw []byte, keys ...string) map[string]json.RawMessage {
	fields := UniqueObjectFields(raw)
	for name := range fields {
		for _, key := range keys {
			if name != key && strings.EqualFold(name, key) {
				return nil
			}
		}
	}
	return fields
}

func (s *LoadStream) point(line []byte) error {
	record := k6Fields(line, "metric", "type", "data")
	var kind, metric string
	if json.Unmarshal(record["metric"], &metric) != nil || metric == "" || json.Unmarshal(record["type"], &kind) != nil || (kind != "Metric" && kind != "Point") {
		return errors.New("invalid k6 metric envelope")
	}
	if kind != "Point" {
		return nil
	}
	switch metric {
	case "pg_tick", "pg_request_starts", "dropped_iterations", "pg_http_ok", "pg_http_failed":
	default:
		return nil // completed HTTP responses and summaries never establish load
	}
	data := k6Fields(record["data"], "tags", "time", "value")
	tags := k6Fields(data["tags"], "pg_operation", "scenario")
	var operation, scenario string
	var at time.Time
	var value int64
	now := s.now()
	if json.Unmarshal(tags["pg_operation"], &operation) != nil || operation == "" || operation != s.origin.OperationID ||
		json.Unmarshal(tags["scenario"], &scenario) != nil || scenario != "pg_load" ||
		json.Unmarshal(data["time"], &at) != nil || at.IsZero() || at.Before(s.since) || at.After(now) ||
		json.Unmarshal(data["value"], &value) != nil || value != 1 {
		return errors.New("invalid k6 point scope, time or counter")
	}
	return s.add(metric, at, now)
}

// A marker after a gap cannot move the original sampling grid. Skip
// wholly missing intervals in O(1); Runtime counts them from the timestamps.
// A marker inside a window proves only its tail, never the entire window.
func (s *LoadStream) resume(at time.Time) {
	start := at
	if !s.current.Start.IsZero() {
		start = at.Add(-(at.Sub(s.current.Start) % s.width))
	}
	if !start.Equal(s.current.Start) {
		s.current = contract.LoadObservation{Start: start}
	}
	s.current.Origin, s.current.End, s.current.Covered = s.origin, start.Add(s.width), at.Equal(start)
	s.lastTick = at
}

// During a gap keep only the latest unsealed interval. A boundary tick
// may arrive after its first counters. Never carry them into a later bucket.
func (s *LoadStream) pendingCount(metric string, at time.Time) {
	if elapsed := at.Sub(s.current.Start); elapsed >= s.width {
		s.current = contract.LoadObservation{Start: at.Add(-(elapsed % s.width))}
	}
	addLoadCount(&s.current, metric)
}

func (s *LoadStream) add(metric string, at, received time.Time) error {
	w := &s.current
	if at.Before(w.Start) {
		return errors.New("late point for sealed k6 window")
	}
	if s.lastTick.IsZero() {
		if metric == "pg_tick" {
			s.resume(at)
		} else if w.Start.IsZero() {
			return errors.New("k6 stream did not start with a coverage marker")
		} else {
			s.pendingCount(metric, at)
		}
		return nil
	}
	if !at.Before(w.End) {
		// An iteration can issue its measured request after a boundary.
		// Keep only the next interval's counters until a tick proves coverage.
		// If even that interval has elapsed, fail closed without filling the gap.
		if metric != "pg_tick" && at.Before(w.End.Add(s.width)) && at.Sub(s.lastTick) <= s.width {
			addLoadCount(&s.next, metric)
			return nil
		}
		continuous := metric == "pg_tick" && at.Sub(s.lastTick) <= s.width
		w.Covered = w.Covered && continuous
		if !w.Covered {
			// Partial point counts are not measurements of the entire window.
			w.Starts, w.Dropped, w.Responses, w.Failed = 0, 0, 0, 0
		}
		w.ReceivedAt = received
		select {
		case s.windows <- *w:
		default:
			return errors.New("k6 observation queue overflow")
		}
		start := w.End
		*w = s.next
		s.next = contract.LoadObservation{}
		if !continuous {
			w.Start = start
			s.lastTick = time.Time{}
			if metric == "pg_tick" {
				s.resume(at)
			} else {
				s.pendingCount(metric, at)
			}
			return nil
		}
		w.Origin, w.Start, w.End, w.Covered = s.origin, start, start.Add(s.width), true
	}
	switch metric {
	case "pg_tick":
		if at.After(s.lastTick) {
			s.lastTick = at
		}
	default:
		addLoadCount(w, metric)
	}
	return nil
}

func addLoadCount(w *contract.LoadObservation, metric string) {
	switch metric {
	case "pg_http_ok":
		w.Responses++
	case "pg_http_failed":
		w.Responses++
		w.Failed++
	case "pg_request_starts":
		w.Starts++
	case "dropped_iterations":
		w.Dropped++
	}
}
