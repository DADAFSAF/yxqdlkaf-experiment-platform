package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func inspectModelTaskReply(t *testing.T, body string) (contract.ControlReceipt, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Task-Instance", "worker")
		w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return modelTaskClient(t, server.URL).Control(t.Context(), contract.ControlCall{
		Action: contract.ActionInspect, Handle: "job", OperationID: "job", Deadline: time.Now().Add(3 * time.Second),
	})
}

func modelTaskClient(t *testing.T, origin string) HTTPTask {
	t.Helper()
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	client, err := executor.NewTaskHTTP(origin, pool, "", "worker")
	if err != nil {
		t.Fatal(err)
	}
	return HTTPTask{HTTP: client, Route: config.HTTPTask{
		Handle: "id", Inspect: "/jobs/{handle}", Status: "state", Released: "released",
		States: map[string]string{"done": "succeeded"}, Model: &config.TaskModel{},
	}}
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
		{"duplicate state", nested + `,"state":"done"`, "", true},
		{"duplicate job", nested + `,"id":"job"`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inspectModelTaskReply(t, `{"id":"job","state":"done","released":true,"usage_complete":true,"real_model_calls":0,"total_tokens":7,"cost_usd_micros":-1,`+tc.extra+"}")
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

func TestModelInspectionAfterInterruption(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/jobs/job" {
			t.Error("unexpected operation during recovery")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reads.Add(1)
		w.Header().Set("X-Task-Instance", "worker")
		w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
		_, _ = w.Write([]byte(`{"id":"job","state":"done","released":true,"usage_complete":true,"real_model_calls":1,"cost_usd_micros":4,"cost_usd_micros":5}`))
	}))
	t.Cleanup(server.Close)
	client := modelTaskClient(t, server.URL)
	call := contract.ControlCall{Action: contract.ActionInspect, Handle: "job", OperationID: "job", Deadline: time.Now().Add(-time.Second)}
	if got, err := client.Control(t.Context(), call); !errors.Is(err, context.DeadlineExceeded) || got.Delivery != contract.NotDispatched || got.Snapshot != nil {
		t.Fatalf("expired read: %+v %v", got, err)
	}
	call.Deadline = time.Now().Add(3 * time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := client.Control(ctx, call); !errors.Is(err, context.Canceled) || got.Delivery != contract.NotDispatched || got.Snapshot != nil {
		t.Fatalf("cancelled read: %+v %v", got, err)
	}
	got, err := modelTaskClient(t, server.URL).Control(t.Context(), call)
	if err != nil || reads.Load() != 1 || got.Snapshot == nil || !got.Snapshot.Reclaimed {
		t.Fatalf("recovery made %d reads: %+v %v", reads.Load(), got, err)
	}
	facts := got.Snapshot.RemoteFacts
	if facts == nil || facts.ModelCalls == nil || *facts.ModelCalls != 1 || facts.CostUSDMicros != nil {
		t.Fatalf("recovered measurements: %+v", facts)
	}
}

func TestRegisteredSimulatedCost(t *testing.T) {
	const trace = "123456789abcdef0123456789abcdef0"
	const reply = `{"id":"job","state":"done","released":true,"usage_complete":true,"real_model_calls":2,"total_tokens":14,"cost_usd_micros":123,"execution_ms":5,"trace_id":"` + trace + `","result":{"schema_version":"items/1","business":{"owner":"job","items":["ok"]}}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Task-Instance", "worker")
		w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(server.Close)
	for _, tc := range []struct {
		name              string
		simulated, scorer bool
	}{
		{"real", false, false}, {"simulated", true, false},
		{"real_score", false, true}, {"simulated_score", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := modelTaskClient(t, server.URL)
			client.Route.Model.SimulatedCost = tc.simulated
			client.Route.Model.ScoreInput = tc.scorer
			client.Route.Model.Assertion = contract.RecordAssertion{Schema: "items/1", Field: "items", SourceField: "owner"}
			client.Route.Evidence = map[string]string{"price": "cost_usd_micros", "time": "execution_ms"}
			got, err := client.Control(t.Context(), contract.ControlCall{
				Action: contract.ActionInspect, Handle: "job", OperationID: "job", Deadline: time.Now().Add(3 * time.Second),
			})
			if err != nil || got.Snapshot == nil || !got.Snapshot.Reclaimed || got.Snapshot.RemoteFacts == nil {
				t.Fatalf("inspection: %+v %v", got, err)
			}
			f := got.Snapshot.RemoteFacts
			if f.ModelCalls == nil || *f.ModelCalls != 2 || f.TotalTokens == nil || *f.TotalTokens != 14 ||
				f.TraceID != trace || f.Records == nil || f.Records.Status != "available" ||
				f.Evidence == nil || string((*f.Evidence)["time"]) != "5" {
				t.Fatalf("lost unrelated facts: %+v", f)
			}
			price, mapped := (*f.Evidence)["price"]
			if tc.simulated {
				if f.CostUSDMicros != nil || mapped {
					t.Fatal("simulated price retained in usage or mapped evidence")
				}
			} else if f.CostUSDMicros == nil || *f.CostUSDMicros != 123 || string(price) != "123" {
				t.Fatal("real price lost")
			}
		})
	}
}

func TestModelTaskUsageCoverage(t *testing.T) {
	const trace = "0123456789abcdef0123456789abcdef"
	const prefix = `{"id":"job","state":"done","released":true,"trace":{"trace_id":"` + trace + `"},`
	for _, tc := range []struct {
		name, usage         string
		calls, tokens, cost int64 // -1 means missing in the receipt projection
	}{
		{"zero", `"usage_complete":true,"real_model_calls":0,"total_tokens":0,"cost_usd_micros":0`, 0, 0, 0},
		{"simulated cost", `"usage_complete":true,"real_model_calls":1,"total_tokens":14,"simulation":{"cost_usd_micros":123}`, 1, 14, -1},
		{"incomplete", `"usage_complete":false,"real_model_calls":1,"total_tokens":14,"cost_usd_micros":123`, -1, -1, -1},
		{"invalid", `"usage_complete":true,"real_model_calls":-1,"total_tokens":14,"cost_usd_micros":9007199254740992`, -1, 14, -1},
		{"duplicate cost", `"usage_complete":true,"real_model_calls":1,"total_tokens":14,"cost_usd_micros":0,"cost_usd_micros":12`, 1, 14, -1},
		{"duplicate completion", `"usage_complete":false,"usage_complete":true,"real_model_calls":1,"total_tokens":14,"cost_usd_micros":12`, -1, -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inspectModelTaskReply(t, prefix+tc.usage+"}")
			if err != nil || got.Snapshot == nil || !got.Snapshot.Reclaimed || got.Snapshot.RemoteFacts == nil {
				t.Fatalf("lost release proof: %+v %v", got, err)
			}
			matches := func(v *int64, want int64) bool {
				return v == nil && want == -1 || v != nil && want >= 0 && *v == want
			}
			f := got.Snapshot.RemoteFacts
			if f.TraceID != trace || !matches(f.ModelCalls, tc.calls) || !matches(f.TotalTokens, tc.tokens) || !matches(f.CostUSDMicros, tc.cost) {
				t.Fatalf("wrong coverage: %+v", f)
			}
		})
	}
}
