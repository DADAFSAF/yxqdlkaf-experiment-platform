package transport

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type versionProbe struct {
	scenario.Store
	scenario.HistoryReader
	ReviewStore
	RunEvidenceSource
	calls []string
}

func (p *versionProbe) FindReport(_ context.Context, run, version string) (persistence.ReportView, error) {
	p.calls = append(p.calls, run+"/"+version)
	return persistence.ReportView{}, sql.ErrNoRows
}
func (p *versionProbe) FindEvidence(_ context.Context, run, id string, ref *contract.Ref) (persistence.RunEvidence, error) {
	key := run + "/" + id
	if ref != nil {
		key += "/" + ref.ID + "/" + ref.Version
	}
	p.calls = append(p.calls, key)
	return persistence.RunEvidence{}, sql.ErrNoRows
}
func (p *versionProbe) Load(_ context.Context, id, version string) (retrospective.Revision, []retrospective.Report, error) {
	p.calls = append(p.calls, id+"/"+version)
	return retrospective.Revision{}, nil, sql.ErrNoRows
}
func (p *versionProbe) FindVersion(_ context.Context, ref scenario.Ref) (scenario.Version, error) {
	p.calls = append(p.calls, ref.ID+"/"+ref.Version)
	return scenario.Version{}, sql.ErrNoRows
}

func (p *versionProbe) Timeline(context.Context, string, int64, int) (persistence.TimelinePage, error) {
	p.calls = append(p.calls, "events")
	return persistence.TimelinePage{}, sql.ErrNoRows
}
func (p *versionProbe) ListEvidence(context.Context, string, string, int) ([]string, error) {
	p.calls = append(p.calls, "list")
	return nil, sql.ErrNoRows
}

func TestVersionQueryScope(t *testing.T) {
	p := &versionProbe{}
	mux := http.NewServeMux()
	for _, err := range []error{RegisterRunQueries(mux, p, "generation"), RegisterRunReports(mux, p, "generation"), RegisterEvidenceQueries(mux, p, nil, false), RegisterScenarios(mux, p, false)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	RegisterRetrospectives(mux, p, p, nil, false)
	events := "runs/r/events?after_seq=0&event_stream_version=" + runQueries{generation: "generation"}.version("r")
	for _, path := range []string{
		"runs/r?run_id=other", "runs/%00", "runs/%ff/report", "runs/%00/events?after_seq=0&event_stream_version=stale",
		events + "&after_seq=1", events + "&event_stream_version=stale", events + "&limit=%zz",
		"runs/r/evidence?after_id=a&after_id=b", "runs/r/evidence?report_id=a&report_version=v1",
		"runs/r/report?version=", "runs/r/report?version=v1&version=v2", "runs/r/report?version=%zz", "runs/r/report?report_version=v2",
		"runs/r/evidence/e?report_id=&report_version=", "runs/r/evidence/e/content?report_id=%zz&report_version=%zz",
		"runs/r/evidence/e?report_id=a&report_id=b&report_version=v1", "runs/r/evidence/e/content?report_id=a&report_version=v1&report_version=v2",
		"retrospectives/%00?version=v1", "retrospectives/%ff/export?version=v1",
		"retrospectives/doc?version=v1&version=%zz", "retrospectives/doc/export?version=%00",
		"scenarios/s/versions/v1?version=v2", "scenarios/s/versions/%00", "scenarios/%ff/versions/v1", "scenarios/s/versions/%20v1",
		"scenarios/compare?left_id=a&left_version=v1&left_version=v2&right_id=b&right_version=v2",
	} {
		p.calls = nil
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/"+path, nil))
		if w.Code != 400 || len(p.calls) != 0 {
			t.Errorf("%s: HTTP %d, storage calls %v", path, w.Code, p.calls)
		}
	}
	for path, want := range map[string]string{
		"scenarios/s/versions/v1": "s/v1",
		events + "&limit=20":      "events", "runs/r/evidence?after_id=a&limit=20": "list", "runs/r/report": "r/", "runs/r/report?version=v12": "r/v12", "runs/r/evidence/e": "r/e",
		"runs/r/evidence/e/content?report_id=a&report_version=v3": "r/e/a/v3",
		"retrospectives/doc/export?version=v4":                    "doc/v4",
	} {
		p.calls = nil
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/"+path, nil))
		if w.Code != 404 || len(p.calls) != 1 || p.calls[0] != want {
			t.Errorf("%s: HTTP %d, storage calls %v", path, w.Code, p.calls)
		}
	}
}

func TestDeleteReviewRejectsPartialVersionBeforeWrite(t *testing.T) {
	mux := http.NewServeMux()
	RegisterConsoleHistory(mux, persistence.ConsoleHistory{}, false)
	for _, path := range []string{"doc?version=v1&version=%zz", "%00?version=v1", "%20doc?version=v1"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/v3/retrospectives/"+path, nil))
		if w.Code != 400 {
			t.Errorf("%s: HTTP %d", path, w.Code)
		}
	}
}

type eventPageStub struct{ page persistence.TimelinePage }

func (p eventPageStub) Timeline(context.Context, string, int64, int) (persistence.TimelinePage, error) {
	return p.page, nil
}
func TestContinuousEventPage(t *testing.T) {
	for _, tc := range []struct {
		seqs []int64
		more bool
		want int
	}{
		{[]int64{2, 3}, false, 200}, {[]int64{2}, true, 200}, {[]int64{3}, false, 503}, {[]int64{2, 4}, false, 503}, {[]int64{2}, false, 503}, {nil, true, 503}, {[]int64{2, 3}, true, 503},
	} {
		page := persistence.TimelinePage{Snapshot: persistence.RunSnapshot{ID: "r", LastEventSeq: 3}, HasMore: tc.more}
		for _, seq := range tc.seqs {
			page.Events = append(page.Events, persistence.RunEvent{Seq: seq})
		}
		mux := http.NewServeMux()
		if err := RegisterRunQueries(mux, eventPageStub{page}, "g"); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/r/events?after_seq=1&event_stream_version="+runQueries{generation: "g"}.version("r"), nil))
		if w.Code != tc.want {
			t.Errorf("seqs %v, more %v: got %d want %d", tc.seqs, tc.more, w.Code, tc.want)
		}
	}
}
