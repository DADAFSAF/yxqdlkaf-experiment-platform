package transport

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type historyFixture struct {
	scenario.Store
	queries []scenario.HistoryFilter
	failure error
}

func (f *historyFixture) History(_ context.Context, q scenario.HistoryFilter) (scenario.HistoryPage, error) {
	f.queries = append(f.queries, q)
	return scenario.HistoryPage{Items: []scenario.Summary{}, Next: q.Before}, f.failure
}

func TestScenarioHistoryRoutes(t *testing.T) {
	fixture := &historyFixture{}
	mux := http.NewServeMux()
	if err := RegisterScenarios(mux, fixture, true); err != nil {
		t.Fatal(err)
	}
	get := func(query string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v3/scenarios?"+query, nil))
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("query %q got %d %s", query, w.Code, w.Body.String())
		}
		return w
	}
	for _, raw := range []string{"limit=0", "limit=101", "limit=x", "q=a&q=b", "before_id=s&before_version=+v1", "before_id=s", "before_version=v1", "q=%00", "sort=name", "q=%ff"} {
		get(raw, 400)
	}
	if len(fixture.queries) != 0 {
		t.Fatal("invalid query reached storage")
	}
	get("", 200)
	if fixture.queries[0].Limit != 20 {
		t.Fatal("wrong default page size")
	}
	w := get("project_id=a%2Bb&q=%E8%AE%A2%E5%8D%95%25&limit=6&before_id=s&before_version=v1", 200)
	var page scenario.HistoryPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	q := fixture.queries[1]
	if q.ProjectID != "a+b" || q.Text != "订单%" || q.Limit != 6 || page.Items == nil || page.Next == nil || page.Next.ID != "s" || page.Next.Version != "v1" {
		t.Fatalf("wrong query or page: %+v %+v", q, page)
	}
	fixture.failure = sql.ErrNoRows
	get("before_id=missing&before_version=v1", 409)
	fixture.failure = context.DeadlineExceeded
	get("", 503)
}
