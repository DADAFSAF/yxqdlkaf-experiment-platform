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
