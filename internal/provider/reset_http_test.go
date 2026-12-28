package provider

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestResetResponseReferences(t *testing.T) {
	ref := contract.Ref{ID: "original", Version: "v1"}
	for _, key := range []string{"approval", "scope", "lease", "baseline", "storage", "prior_proof"} {
		t.Run(key, func(t *testing.T) {
			req := map[string]any{"run_id": "r", key: ref}
			check := func(value string, accept bool) {
				t.Helper()
				body := `{"run_id":"r"`
				if value != "" {
					body += `,"` + key + `":` + value
				}
				raw := executor.ProxyResponse{Status: http.StatusOK, Body: []byte(body + "}")}
				if _, err := resetResponse(raw, http.StatusOK, req); (err == nil) != accept {
					t.Errorf("echo %s: %v", value, err)
				}
			}
			check("", true)
			check(`{"version":"v1","id":"original"}`, true)
			for _, bad := range []string{"null", "false", `{"id":"original"}`, `{"id":"other","version":"v1"}`, `{"id":"original","version":"v2"}`, `{"id":"other","id":"original","version":"v1"}`, `{"id":"original","version":"v2","ver\u0073ion":"v1"}`} {
				check(bad, false)
			}
		})
	}
}

func TestResetAcceptanceClearance(t *testing.T) {
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	permit := contract.ResetClearance{RunID: "r", PlanDigest: "p", BindingSHA256: "b", Proof: contract.Ref{ID: "site", Version: "v1"}, CheckedAt: stamp, ValidUntil: stamp.Add(time.Minute)}
	request := map[string]any{"action": "reset", "clearance": permit}
	check := func(echo *contract.ResetClearance, ok bool) {
		t.Helper()
		response := map[string]any{"action": "reset", "handle": "h"}
		if echo != nil {
			response["clearance"] = echo
		}
		body, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		_, err = resetResponse(executor.ProxyResponse{Status: http.StatusAccepted, Body: body}, http.StatusAccepted, request)
		if (err == nil) != ok {
			t.Errorf("accepted=%t, echo=%+v", err == nil, echo)
		}
	}
	check(nil, true)
	check(&permit, true)
	for _, change := range []func(*contract.ResetClearance){
		func(c *contract.ResetClearance) { c.Proof.Version = "v2" },
		func(c *contract.ResetClearance) { c.RunID = "other" },
		func(c *contract.ResetClearance) { c.PlanDigest = "other" },
		func(c *contract.ResetClearance) { c.BindingSHA256 = "other" },
		func(c *contract.ResetClearance) { c.CheckedAt = c.CheckedAt.Add(-time.Second) },
		func(c *contract.ResetClearance) { c.ValidUntil = c.ValidUntil.Add(time.Hour) },
	} {
		changed := permit
		change(&changed)
		check(&changed, false)
	}
}

func TestResetVerificationRejectsIncompleteIdentity(t *testing.T) {
	prior := contract.Ref{ID: "clearance", Version: "v1"}
	for _, v := range []ResetVerification{
		{ResetHandle: "reset", PriorProof: prior},
		{MountHandle: "mount", PriorProof: prior},
		{MountHandle: "mount", ResetHandle: "reset"},
		{MountHandle: "reset", ResetHandle: "reset", PriorProof: prior},
		{Observation: &contract.ResetBaseline{}, ResetHandle: "bad/handle", PriorProof: prior},
	} {
		// No executor is bound. Rejection must precede any HTTP request.
		if _, err := (ResetHTTP{}).Verify(t.Context(), v); err != errResetReply {
			t.Errorf("incomplete identity %+v: %v", v, err)
		}
	}
}
