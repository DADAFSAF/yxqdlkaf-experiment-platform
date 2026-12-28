package provider

import (
	"strings"
	"testing"
)

func TestK6SummaryExactFields(t *testing.T) {
	const body = `{"operation_id":"op","iterations":2,"starts":3,"include_timeouts":false,"dropped_iterations":0,"p95_ms":1.25}`
	got, err := decodeK6Summary(strings.NewReader(body), "op", false)
	if err != nil || got.Starts == nil || *got.Starts != 3 || got.P95MS == nil || *got.P95MS != 1.25 || got.Dropped == nil || *got.Dropped != 0 {
		t.Fatalf("valid summary: %+v %v", got, err)
	}
	sparse, err := decodeK6Summary(strings.NewReader(`{"operation_id":"op","iterations":1,"include_timeouts":true}`), "op", true)
	if err != nil || sparse.Starts != nil || sparse.Dropped != nil || sparse.P95MS != nil {
		t.Fatalf("missing counters: %+v %v", sparse, err)
	}
	for _, prefix := range []string{
		`"operation_id":"other"`, `"\u006fperation_id":"other"`, `"OPERATION_ID":"other"`,
		`"iterations":-1`, `"STARTS":0`, `"sta\u0072ts":0`, `"include_timeouts":true`,
		`"dropped_iterations":8`, `"p95_ms":99`,
	} {
		if _, err := decodeK6Summary(strings.NewReader("{"+prefix+","+body[1:]), "op", false); err == nil {
			t.Errorf("accepted conflicting summary field %s", prefix)
		}
	}
}
