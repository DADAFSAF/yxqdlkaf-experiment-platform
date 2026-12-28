package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestScoreRequestOriginal(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var data struct {
			Key      string
			Evidence contract.ScoreEvidence `json:"score_evidence"`
		}
		if json.NewDecoder(r.Body).Decode(&data) != nil || data.Key != "op" || data.Evidence.Attempt != "parent" || data.Evidence.Records.Digest != "d" {
			t.Error("wrong input")
		}
		w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
		w.Header().Set("X-Task-Instance", "test")
		_, _ = w.Write([]byte(`{"id":"op"}`))
	}))
	t.Cleanup(server.Close)
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	client, err := executor.NewTaskHTTP(server.URL, pool, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	p := HTTPTask{HTTP: client, Route: config.HTTPTask{Start: "/jobs", Handle: "id", RequestKey: "key", Model: &config.TaskModel{ScoreInput: true}}}
	deadline := time.Now().Add(4 * time.Second)
	call := contract.StartCall{Permit: resetTestPermit{deadline}, Intent: contract.OperationIntent{OperationID: "op", RunID: "r", StepKey: "sa", AttemptID: "score", ExternalKey: "op", Deadline: deadline,
		Binding: []byte(`{"score_from":{"step":"a","output":"records"}}`), ModelReservation: &contract.ModelReservation{First: "sa", Scores: "a", PerStep: 1},
		Payload: []byte(`{"path":"/jobs","key":"key","body":{"key":"op","score_evidence":{"step_key":"a","run_id":"r","attempt_id":"parent","task_id":"job","records":{"status":"available","sha256":"d"}}}}`)}}
	ordinary := call.Intent
	ordinary.ModelReservation = &contract.ModelReservation{First: "a", Second: "b", PerStep: 1}
	ordinary.StepKey = "b"
	ordinary.Binding = []byte("{}")
	if err := (HTTPTask{}).validateScore(ordinary, capability.HTTPTaskIntent{}); err != nil {
		t.Fatal(err)
	}
	before := call.Identity()
	call.Intent.ModelReservation.Scores = "b"
	if before == call.Identity() {
		t.Fatal("permit ignores changed reservation")
	}
	if got, err := p.Start(t.Context(), call); err == nil || got.Delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatal("foreign score sent")
	}
	call.Intent.ModelReservation.Scores = "a"
	p.Route.Model.ScoreInput = false
	if got, err := p.Start(t.Context(), call); err == nil || got.Delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatal("score sent after target stopped accepting evidence")
	}
	reservation := call.Intent.ModelReservation
	call.Intent.ModelReservation = nil
	if got, err := p.Start(t.Context(), call); err == nil || got.Delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatal("frozen score downgraded to ordinary HTTP")
	}
	call.Intent.ModelReservation = reservation
	p.Route.Model.ScoreInput = true
	call.Intent.ModelReservation.First = "sb"
	if got, err := p.Start(t.Context(), call); err == nil || got.Delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatal("score sent with a different scoring step's allowance")
	}
	call.Intent.ModelReservation.First = "sa"
	if got, err := p.Start(t.Context(), call); err != nil || got.Handle != "op" || calls.Load() != 1 {
		t.Fatalf("start: %+v %v", got, err)
	}
}
