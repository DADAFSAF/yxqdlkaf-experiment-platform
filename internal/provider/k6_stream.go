package provider

import (
	"bytes"
	"encoding/json"
	"errors"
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

func (s *LoadStream) point(line []byte) error {
	var record struct {
		Type, Metric string
		Data         json.RawMessage
	}
	if json.Unmarshal(line, &record) != nil || record.Metric == "" || (record.Type != "Metric" && record.Type != "Point") {
		return errors.New("invalid k6 metric envelope")
	}
	if record.Type != "Point" {
		return nil
	}
	switch record.Metric {
	case "pg_tick", "pg_request_starts", "dropped_iterations", "pg_http_ok", "pg_http_failed":
	default:
		return nil // completed HTTP responses and summaries never establish load
	}
	var data struct {
		Time  time.Time
		Value int64
		Tags  struct {
			Scenario  string
			Operation string `json:"pg_operation"`
		}
	}
	now := s.now()
	if json.Unmarshal(record.Data, &data) != nil || data.Tags.Operation != s.origin.OperationID || data.Tags.Scenario != "pg_load" ||
		data.Time.Before(s.since) || data.Time.After(now) || data.Value != 1 {
		return errors.New("invalid k6 point scope, time or counter")
	}
	return s.add(record.Metric, data.Time, now)
}

func (s *LoadStream) add(metric string, at, received time.Time) error {
	w := &s.current
	if !w.Start.IsZero() && s.lastTick.IsZero() {
		// A gap that ended with a non-marker does not establish coverage.
		if metric != "pg_tick" {
			return nil
		}
		if at.Before(w.Start) {
			return errors.New("out-of-order k6 coverage marker")
		}
		*w = contract.LoadObservation{}
	}
	if w.Start.IsZero() {
		if metric != "pg_tick" {
			return errors.New("k6 stream did not start with a coverage marker")
		}
		*w = contract.LoadObservation{Origin: s.origin, Start: at, End: at.Add(s.width)}
		s.lastTick = at
		return nil
	}
	if at.Before(w.Start) {
		return errors.New("late point for sealed k6 window")
	}
	if !at.Before(w.End) {
		// An iteration can issue its measured request after a boundary.
		// Keep only the next interval's counters until a tick proves coverage.
		// If even that interval has elapsed, fail closed without filling the gap.
		if metric != "pg_tick" && at.Before(w.End.Add(s.width)) && at.Sub(s.lastTick) <= s.width {
			addLoadCount(&s.next, metric)
			return nil
		}
		w.Covered = metric == "pg_tick" && at.Sub(s.lastTick) <= s.width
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
		if !w.Covered {
			start = at
			s.lastTick = time.Time{}
			s.next = contract.LoadObservation{}
		}
		*w = s.next
		w.Origin, w.Start, w.End = s.origin, start, start.Add(s.width)
		s.next = contract.LoadObservation{}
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
