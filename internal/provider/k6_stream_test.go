package provider

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestK6PointCoverage(t *testing.T) {
	begin := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	origin := contract.LoadOrigin{OperationID: "op"}
	point := func(metric string, ms int) string {
		at := begin.Add(time.Duration(ms) * time.Millisecond)
		return fmt.Sprintf(`{"metric":%q,"type":"Point","data":{"time":%q,"value":1,"tags":{"pg_operation":"op","scenario":"pg_load"}}}`, metric, at.Format(time.RFC3339Nano)) + "\n"
	}
	stream := newLoadStream(origin, begin, time.Second)
	stream.now = func() time.Time { return begin.Add(10 * time.Second) }
	pipe := k6Pipe{stream}
	input := point("pg_tick", 0) + point("http_reqs", 20) + point("pg_tick", 1000) + point("pg_request_starts", 1001) + point("dropped_iterations", 1100) + point("pg_tick", 2000) + point("pg_tick", 4400)
	for _, b := range []byte(input) {
		_, _ = pipe.Write([]byte{b})
	}
	if stream.Err() != nil || len(stream.windows) != 3 {
		t.Fatalf("windows=%d err=%v", len(stream.windows), stream.Err())
	}
	zero, one, gap := <-stream.Windows(), <-stream.Windows(), <-stream.Windows()
	if !zero.Covered || zero.Starts != 0 || !one.Covered || one.Starts != 1 || one.Dropped != 1 || gap.Covered || !zero.End.Equal(one.Start) {
		t.Fatalf("invalid coverage: %+v %+v %+v", zero, one, gap)
	}
	_, _ = pipe.Write([]byte(point("pg_request_starts", 1200)))
	if stream.Err() == nil {
		t.Fatal("late point altered sealed coverage")
	}
}

func TestK6StreamStopsTrustingBadInput(t *testing.T) {
	for name, record := range map[string]string{
		"broken": "bad\n", "oversized": strings.Repeat("x", maxK6Line+1),
		"truncated": "{\"metric\":", "other operation": `{"metric":"pg_tick","type":"Point","data":{"time":"2026-01-01T00:00:00Z","value":1,"tags":{"pg_operation":"old","scenario":"pg_load"}}}` + "\n",
	} {
		s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, time.Time{}, time.Second)
		s.now = func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }
		p := k6Pipe{s}
		if n, err := p.Write([]byte(record)); n != len(record) || err != nil {
			t.Fatalf("%s stopped pipe draining", name)
		}
		if p.Close() == nil || len(s.windows) != 0 {
			t.Fatalf("trusted %s", name)
		}
	}
}

func TestK6SlowConsumerDisablesLiveStream(t *testing.T) {
	begin := time.Now()
	s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, begin, time.Second)
	p := k6Pipe{s}
	for n := 0; n <= cap(s.windows)+1; n++ {
		at := begin.Add(time.Duration(n) * time.Second)
		line := fmt.Sprintf(`{"metric":"pg_tick","type":"Point","data":{"time":%q,"value":1,"tags":{"pg_operation":"op","scenario":"pg_load"}}}`, at.Format(time.RFC3339Nano)) + "\n"
		s.now = func() time.Time { return at }
		if count, err := p.Write([]byte(line)); err != nil || count != len(line) {
			t.Fatal("backpressure blocked stdout")
		}
	}
	if len(s.windows) != cap(s.windows) || s.Err() == nil {
		t.Fatal("overflow did not invalidate the live stream")
	}
}

// An auxiliary request started just before the boundary. The measured request
// starts just after it, ahead of the next scheduled iteration marker.
func TestK6RequestBeforeNextTick(t *testing.T) {
	begin := time.Now()
	s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, begin, time.Second)
	add := func(metric string, ms int) {
		at := begin.Add(time.Duration(ms) * time.Millisecond)
		if err := s.add(metric, at, at); err != nil {
			t.Fatal(err)
		}
	}
	add("pg_tick", 0)
	add("pg_request_starts", 10)
	add("pg_tick", 990)
	add("pg_request_starts", 1000)
	add("dropped_iterations", 1001)
	if len(s.windows) != 0 {
		t.Fatal("sealed a window without the covering tick")
	}
	add("pg_tick", 1200)
	add("pg_tick", 2000)
	if len(s.windows) != 2 {
		t.Fatal("expected two closed windows")
	}
	first, second := <-s.Windows(), <-s.Windows()
	if !first.Covered || !second.Covered || first.Starts != 1 || second.Starts != 1 || first.Dropped != 0 || second.Dropped != 1 || !first.End.Equal(second.Start) {
		t.Fatalf("misattributed boundary events: %+v, %+v", first, second)
	}
}

func TestK6RejectsAmbiguousObservations(t *testing.T) {
	const point = `{"type":"Point","metric":"pg_tick","data":{"time":"2026-01-01T00:00:00Z","value":1,"tags":{"scenario":"pg_load","pg_operation":"op"}}}`
	for _, pair := range [][2]string{
		{`"metric":`, `"metric":"pg_http_failed","metric":`},
		{`"value":`, `"value":0,"value":`},
		{`"pg_operation":`, `"pg_operation":"other","pg_operation":`},
		{`"scenario":`, `"SCENARIO":"other","scenario":`},
		{`"pg_operation":`, `"PG_OPERATION":`},
	} {
		s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, time.Time{}, time.Second)
		s.now = func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }
		p := k6Pipe{s}
		for _, line := range []string{strings.Replace(point, pair[0], pair[1], 1), point, strings.Replace(point, "00Z", "01Z", 1)} {
			if n, err := p.Write([]byte(line + "\n")); err != nil || n != len(line)+1 {
				t.Fatal("failed to drain")
			}
		}
		if p.Close() == nil || len(s.windows) != 0 {
			t.Errorf("trusted ambiguous field %s", pair[1])
		}
	}
}

func TestK6ResumeOnOriginalGrid(t *testing.T) {
	for _, first := range []string{"pg_tick", "pg_http_failed"} {
		t.Run(first, func(t *testing.T) {
			start := time.Date(2026, 1, 1, 0, 0, 0, 71000000, time.UTC)
			s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, start, time.Second)
			add := func(metric string, ms int) {
				t.Helper()
				at := start.Add(time.Duration(ms) * time.Millisecond)
				if err := s.add(metric, at, at); err != nil {
					t.Fatal(err)
				}
			}
			add("pg_tick", 0)
			add("pg_request_starts", 30)
			add(first, 1250)
			add("pg_tick", 1400)
			add("pg_request_starts", 1500)
			add("pg_tick", 1950)
			add("pg_request_starts", 2000)
			add("pg_tick", 2200)
			add("pg_http_ok", 2400)
			add("pg_tick", 3000)
			if len(s.windows) != 3 {
				t.Fatalf("expected two missing windows followed by a full window, got %d", len(s.windows))
			}
			for i := 0; i < 3; i++ {
				w := <-s.windows
				if !w.Start.Equal(start.Add(time.Duration(i)*time.Second)) || !w.End.Equal(w.Start.Add(time.Second)) || w.Covered != (i == 2) {
					t.Fatalf("window %d moved or trusted partial coverage: %+v", i, w)
				}
				if i < 2 && (w.Starts != 0 || w.Responses != 0 || w.Failed != 0) || i == 2 && (w.Starts != 1 || w.Responses != 1 || w.Failed != 0) {
					t.Fatalf("misattributed counters: %+v", w)
				}
			}
			add("pg_tick", 5000)
			add("pg_request_starts", 5001)
			add("pg_tick", 6000)
			if len(s.windows) != 2 {
				t.Fatal("unexpected backfill across a gap")
			}
			missing, full := <-s.windows, <-s.windows
			if missing.Covered || !full.Covered || full.Starts != 1 || !full.Start.Equal(start.Add(5*time.Second)) {
				t.Fatal("a tick exactly on a boundary must start a new complete interval")
			}
		})
	}
}

func TestK6GapRejectsLateMarkerBeforeResume(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, start, time.Second)
	if err := s.add("pg_tick", start, start); err != nil {
		t.Fatal(err)
	}
	received := start.Add(1500 * time.Millisecond)
	if err := s.add("pg_http_ok", received, received); err != nil {
		t.Fatal(err)
	}
	if len(s.windows) != 1 || (<-s.windows).Covered {
		t.Fatal("missing interval was not sealed")
	}
	if err := s.add("pg_tick", start.Add(900*time.Millisecond), received); err == nil {
		t.Fatal("late tick reopened an already sealed missing interval")
	}
}

func TestK6RecoveryKeepsEarlyCounters(t *testing.T) {
	for _, first := range []int{1500, 2000} {
		start := time.Unix(100, 0)
		s := newLoadStream(contract.LoadOrigin{OperationID: "op"}, start, time.Second)
		add := func(metric string, ms int) {
			at := start.Add(time.Duration(ms) * time.Millisecond)
			if err := s.add(metric, at, start.Add(4*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		add("pg_tick", 0)
		add("pg_http_failed", first)
		add("pg_request_starts", 2010)
		add("pg_tick", 2000)
		add("pg_tick", 3000)
		if len(s.windows) != 2 || (<-s.windows).Covered {
			t.Fatal("expected a gap followed by one recovered interval")
		}
		w := <-s.windows
		want := 0
		if first == 2000 {
			want = 1
		}
		if !w.Covered || w.Starts != 1 || int(w.Responses) != want || int(w.Failed) != want {
			t.Fatalf("first=%d lost or reassigned counters: %+v", first, w)
		}
	}
}
