package transport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestPublicEventKeepsSeparateRemoteExitAndReclaim(t *testing.T) {
	event := persistence.RunEvent{Kind: "execution_receipt_recorded", Payload: []byte(`{"fact":{"snapshot":{"RemoteStatus":"succeeded","Exited":true,"Reclaimed":false}}}`)}
	view := publicEvent(event)
	if view.RemoteExited == nil || !*view.RemoteExited || view.RemoteReclaimed == nil || *view.RemoteReclaimed {
		t.Fatalf("unexpected remote flags: %+v", view)
	}
	event.Payload = []byte(`{"fact":{"snapshot":{"Exited":true,"Reclaimed":true}}}`)
	view = publicEvent(event)
	if view.RemoteExited != nil || view.RemoteReclaimed != nil {
		t.Fatal("local process flags presented as remote evidence")
	}
}

func TestPublicEventExposesOnlyDecisionReferences(t *testing.T) {
	event := persistence.RunEvent{Payload: []byte(`{"receipt_seq":2,"prerequisites":[{"step_key":"producer","event_seq":3,"condition":"when_ready","status":"ready","handle":"private"}],"blocked_by":{"step_key":"source","event_seq":4,"condition":"output","status":"failed","output":"capture","input":"sample"},"handle":"private"}`)}
	event.Kind = "step_ready"
	if v := publicEvent(event); v.ReceiptSeq != 2 || v.BlockedBy != nil || len(v.Prerequisites) != 0 {
		t.Fatal(v)
	}
	event.Kind = "step_schedulable"
	v := publicEvent(event)
	if len(v.Prerequisites) != 1 || v.Prerequisites[0].EventSeq != 3 || v.ReceiptSeq != 0 || v.BlockedBy != nil {
		t.Fatal(v)
	}
	data, err := json.Marshal(v)
	if err != nil || bytes.Contains(data, []byte("private")) {
		t.Fatalf("unexpected projection %s %v", data, err)
	}
	event.Kind = "step_finished"
	if v := publicEvent(event); v.BlockedBy == nil || v.BlockedBy.Input != "sample" || v.BlockedBy.Output != "capture" || len(v.Prerequisites) != 0 {
		t.Fatal(v)
	}
}

func TestPublicLoadWindow(t *testing.T) {
	e := persistence.RunEvent{Kind: "load_observation", StepKey: "load", AttemptID: "a", OccurredAt: time.Unix(1, 0)}
	const prefix = `{"window_start":"1970-01-01T00:00:00Z","window_end":"1970-01-01T00:00:01Z","endpoint":"private",`
	e.Payload = []byte(prefix + `"covered":true,"starts":0,"failed":0,"responses":0,"dropped_iterations":0}`)
	b, err := json.Marshal(publicEvent(e))
	if err != nil || bytes.Contains(b, []byte("private")) || !bytes.Contains(b, []byte(`"starts":0`)) {
		t.Fatalf("counts: %s %v", b, err)
	}
	e.Payload = []byte(prefix + `"covered":false,"starts":9}`)
	if w := publicEvent(e).LoadWindow; w == nil || w.Starts != nil || *w.Covered {
		t.Fatal("gap has counts")
	}
	for _, suffix := range []string{`"covered":true}`, `"covered":true,"starts":1,"responses":0,"failed":1,"dropped_iterations":0}`} {
		e.Payload = []byte(prefix + suffix)
		if publicEvent(e).LoadWindow != nil {
			t.Fatal("invalid counts accepted")
		}
	}
	e.Kind = "step_ready"
	e.Seq = 4
	e.Payload = []byte(`{"load_observation_seq":3}`)
	if v := publicEvent(e); v.LoadObservationSeq != 3 || v.ReceiptSeq != 0 {
		t.Fatal("wrong readiness reference")
	}
}

func TestLoadWindowOnEventRoute(t *testing.T) {
	page := persistence.TimelinePage{Snapshot: persistence.RunSnapshot{ID: "r", LastEventSeq: 3}, Events: []persistence.RunEvent{
		{Seq: 2, Kind: "load_observation", StepKey: "load", AttemptID: "a", OccurredAt: time.Unix(1, 0), Payload: []byte(`{"window_start":"1970-01-01T00:00:00.500Z","window_end":"1970-01-01T00:00:01Z","covered":true,"starts":12,"responses":10,"failed":1,"dropped_iterations":0,"endpoint":"private"}`)},
		{Seq: 3, Kind: "step_ready", StepKey: "load", AttemptID: "a", Payload: []byte(`{"load_observation_seq":2}`)},
	}}
	mux := http.NewServeMux()
	if err := RegisterRunQueries(mux, eventPageStub{page}, "g"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/r/events?after_seq=1&event_stream_version="+runQueries{generation: "g"}.version("r"), nil))
	var body struct {
		Events []eventView `json:"events"`
		Next   int64       `json:"next_after_seq"`
	}
	if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte("private")) || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Next != 3 || len(body.Events) != 2 || body.Events[1].LoadObservationSeq != 2 {
		t.Fatalf("unexpected page %d: %s", w.Code, w.Body)
	}
	sample := body.Events[0].LoadWindow
	if sample == nil || sample.Starts == nil || *sample.Starts != 12 || sample.End.Sub(sample.Start) != 500*time.Millisecond {
		t.Fatal("lost measured window")
	}
}

func TestPublicMiddlewareEvidence(t *testing.T) {
	for _, label := range []string{"checks_passed", "checks_failed", "checks_missing", "binding_changed", "binding_unconfirmed", "awaiting_result", "private-raw-response"} {
		raw := []byte(`{"fact":{"snapshot":{"RemoteStatus":"succeeded","MiddlewareEvidence":"` + label + `","Preflight":{"plan_digest":"private-hash"},"Reclaimed":false}}}`)
		v := publicEvent(persistence.RunEvent{Kind: "execution_receipt_recorded", Payload: raw})
		body, err := json.Marshal(v)
		if err != nil || bytes.Contains(body, []byte("private-")) || v.RemoteReclaimed == nil || *v.RemoteReclaimed {
			t.Fatal(string(body), err)
		}
		if label != "private-raw-response" && v.MiddlewareEvidence != label {
			t.Fatal(label, v.MiddlewareEvidence)
		}
	}
}
