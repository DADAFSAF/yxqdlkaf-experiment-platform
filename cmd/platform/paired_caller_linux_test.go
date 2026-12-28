package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestPairedCallerRecovery(t *testing.T) {
	if os.Getenv("PG_V3_TEST_TOXIPROXY") == "" {
		t.Skip("requires isolated Toxiproxy")
	}
	testK6(t, "paired_caller")
}

type callerSample struct {
	Start, End int64
	Key, Reply string
	Status     int
}

// Collect what the original k6 caller saw. These observations stay outside
// platform scoring and must not grant permission to inject or release a slot.
func pairedCallerScript(t *testing.T) ([]byte, func(*sql.DB)) {
	var mu sync.Mutex
	var samples []callerSample
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var row callerSample
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&row) != nil {
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		samples = append(samples, row)
		mu.Unlock()
		w.WriteHeader(204)
	}))
	t.Cleanup(sink.Close)
	script := fmt.Sprintf(`import http from 'k6/http';
 import exec from 'k6/execution';
 export default function(sample,send){
   const key='item-'+exec.scenario.iterationInTest;
   const start=Date.now();
   const res=send(sample,{headers:{'X-Item':key}});
   const end=Date.now();
   http.post(%q,JSON.stringify({start,end,key,status:res.status,reply:res.body}));
 }`, sink.URL)
	return []byte(script), func(db *sql.DB) {
		t.Helper()
		var run string
		proxyOK(t, db.QueryRowContext(t.Context(), "SELECT run_id FROM runs").Scan(&run))
		mux := http.NewServeMux()
		proxyOK(t, transport.RegisterRunReports(mux, persistence.Evaluations{DB: db}, "test"))
		var report struct{ Result evaluation.Result }
		replayCall(t, mux, "runs/"+run+"/report?version=v1", "", nil, 200, &report)
		p := report.Result.Intervention
		if p == nil || p.RecoveryStart.Before(p.RemovalConfirmedAt) {
			t.Fatal("missing recovery interval")
		}
		mu.Lock()
		defer mu.Unlock()
		checkCallerIntervals(t, p, samples)
	}
}

func checkCallerIntervals(t *testing.T, p *evaluation.LoadIntervention, samples []callerSample) {
	t.Helper()
	seen := map[string]bool{}
	var before, during, after []int64
	for _, s := range samples {
		if s.Key == "" || seen[s.Key] || s.Reply != "accepted:"+s.Key || s.Status != 200 || s.End < s.Start {
			t.Fatalf("unexpected caller observation %+v", s)
		}
		seen[s.Key] = true
		start, end := time.UnixMilli(s.Start), time.UnixMilli(s.End)
		elapsed := s.End - s.Start
		switch {
		case !start.Before(p.StableStart) && end.Before(p.RuleAcceptedAt):
			before = append(before, elapsed)
		case !start.Before(p.RuleAcceptedAt) && end.Before(p.RuleMatchedAt):
			during = append(during, elapsed)
		case !start.Before(p.RecoveryStart) && end.Before(p.RecoveryEnd):
			after = append(after, elapsed)
		}
	}
	median := func(values []int64) int64 {
		if len(values) < 3 {
			t.Fatalf("insufficient samples: %d/%d/%d", len(before), len(during), len(after))
		}
		slices.Sort(values)
		return values[len(values)/2]
	}
	base, delayed, recovered := median(before), median(during), median(after)
	t.Logf("caller samples %d/%d/%d, median ms %d/%d/%d", len(before), len(during), len(after), base, delayed, recovered)
	// Only a fixture assertion for the 25 ms loopback toxic.
	if delayed < base+15 || delayed < recovered+15 {
		t.Fatal("caller did not observe delay and recovery")
	}
}
