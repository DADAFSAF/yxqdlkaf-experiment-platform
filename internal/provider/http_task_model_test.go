package provider

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestTaskRecordsChecksLimitsBeforeGrading(t *testing.T) {
	rule := contract.RecordAssertion{Schema: "items/1", Field: "items", SourceField: "owner"}
	for _, tc := range []struct{ name, data, status string }{
		{"empty array", "[]", "available"},
		{"512 entries", "[" + strings.Repeat(`"x",`, 511) + `"y"]`, "available"},
		{"bad entry within limit", "[" + strings.Repeat(`"x",`, 511) + "false]", "invalid_format"},
		{"null entry", "[null]", "invalid_format"},
		{"513 with bad entry", "[false" + strings.Repeat(`,"x"`, 512) + "]", "output_too_large"},
		{"8192 bytes", `["` + strings.Repeat("x", 8188) + `"]`, "available"},
		{"8193 bytes", `["` + strings.Repeat("x", 8189) + `"]`, "output_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"schema_version":"items/1","business":{"owner":"job1","items":` + tc.data + "}}")
			got := taskRecords(raw, "job1", rule)
			if got.Status != tc.status || (got.Digest == "") != (tc.status == "output_too_large") || tc.status != "available" && len(got.Fingerprints) != 0 {
				t.Fatalf("status=%s digest=%q fingerprints=%d", got.Status, got.Digest, len(got.Fingerprints))
			}
		})
	}
}

func TestModelTaskTraceFromReleasedOriginal(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const field = `"trace_id":"` + id + `"`
	const nested = `"trace":{` + field + `,"spans":["private"]}`
	for _, tc := range []struct {
		name, extra, want string
		reject            bool
	}{
		{"nested", nested, id, false},
		{"flat", field, id, false},
		{"nested duplicate", `"trace":{` + field + `, "trace_id":null}`, "", false},
		{"case alias", `"trace":{` + field + `, "Trace_ID":null}`, "", false},
		{"duplicate trace", nested + "," + nested, "", false},
		{"duplicate flat", field + "," + field, "", false},
		{"ambiguous", field + "," + nested, "", false},
		{"zero", `"trace":{"trace_id":"00000000000000000000000000000000"}`, "", false},
		{"duplicate release", nested + `,"released":false`, "", true},
		{"duplicate job", nested + `,"id":"job"`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Task-Instance", "worker")
				w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
				_, _ = w.Write([]byte(`{"id":"job","state":"done","released":true,"usage_complete":true,"real_model_calls":0,"total_tokens":7,"cost_usd_micros":-1,` + tc.extra + "}"))
			}))
			t.Cleanup(server.Close)
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			client, err := executor.NewTaskHTTP(server.URL, pool, "", "worker")
			if err != nil {
				t.Fatal(err)
			}
			p := HTTPTask{HTTP: client, Route: config.HTTPTask{Handle: "id", Inspect: "/jobs/{handle}", Status: "state", Released: "released", States: map[string]string{"done": "succeeded"}, Model: &config.TaskModel{}}}
			got, err := p.Control(t.Context(), contract.ControlCall{Action: contract.ActionInspect, Handle: "job", OperationID: "job", Deadline: time.Now().Add(3 * time.Second)})
			if tc.reject {
				if err == nil || got.Snapshot != nil {
					t.Fatalf("accepted ambiguous control reply: %+v", got)
				}
				return
			}
			if err != nil || got.Snapshot == nil || !got.Snapshot.Reclaimed || got.Snapshot.RemoteFacts == nil {
				t.Fatalf("lost release proof: %+v %v", got, err)
			}
			facts := got.Snapshot.RemoteFacts
			if facts.TraceID != tc.want || facts.ModelCalls == nil || *facts.ModelCalls != 0 || facts.TotalTokens == nil || *facts.TotalTokens != 7 || facts.CostUSDMicros != nil || facts.Evidence != nil {
				t.Fatalf("unexpected projection: %+v", facts)
			}
		})
	}
}
