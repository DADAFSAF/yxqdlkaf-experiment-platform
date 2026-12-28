package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestManualRetention(t *testing.T) {
	upstream := &delayedTask{terminalStatus: "cancelled"}
	settings := remoteTestSettings(t, upstream)
	type asset struct {
		Ref          contract.Ref
		Retained     bool
		Can          bool       `json:"can_retain"`
		Expires      *time.Time `json:"expires_at"`
		Availability string
	}
	const post = "artifacts/retain"
	const path = "load-datasets?project_id=shop"
	var first, second, third asset
	var run string
	if !t.Run("write", func(t *testing.T) {
		h, db := replayService(t, settings)
		run = launchRemoteTimeout(t, h)
		waitForCleanupPending(t, h, run, "cancelled")
		upstream.confirmed.Store(true)
		verifyTimeoutReport(t, h, run, "cancelled")
		replayCall(t, h, path, "keep-first", []byte("one"), 201, &first)
		if !first.Can || first.Retained || first.Expires == nil {
			t.Fatalf("initial: %+v", first)
		}
		for i, v := range []*asset{&second, &third} {
			replayCall(t, h, path+"&file_id="+first.Ref.ID, []string{"keep-second", "leave-third"}[i], []byte("two"), 201, v)
		}
		if _, err := db.Exec(`INSERT INTO evidence(evidence_id,run_id,artifact_id,source_ref,observed_at)
   SELECT 'file-two',$1,artifact_id,'{}',now() FROM artifacts WHERE file_id=$2 AND version=2`, strings.TrimPrefix(run, "runs/"), first.Ref.ID); err != nil {
			t.Fatal(err)
		}
		// An upload association on its own cannot establish consumption.
		replayCall(t, h, run+"/evidence/file-two", "", nil, 404, nil)
		recordFixtureUses(t, db, strings.TrimPrefix(run, "runs/"), second.Ref.ID)
		replayCall(t, h, run+"/evidence/file-two", "", nil, 200, nil)
		wrong := map[string]any{"ref": first.Ref, "project_id": "other"}
		replayCall(t, h, post, "", wrong, 404, nil)
		wrong["run_id"] = "other"
		replayCall(t, h, post, "", wrong, 400, nil)
		sample := map[string]any{"ref": first.Ref, "project_id": "shop"}
		ro := http.NewServeMux()
		transport.RegisterRetention(ro, persistence.RunEvidenceReader{}, nil)
		replayCall(t, ro, post, "", sample, 503, nil)
		for range 2 {
			var result asset
			replayCall(t, h, post, "", sample, 200, &result)
			if !result.Retained || result.Ref != first.Ref || result.Expires != nil || result.Can {
				t.Fatalf("write: %+v", result)
			}
		}
		scope := map[string]any{"run_id": strings.TrimPrefix(run, "runs/"), "evidence_id": "file-two", "ref": third.Ref}
		replayCall(t, h, post, "", scope, 404, nil)
		scope["ref"] = second.Ref
		scope["report"] = contract.Ref{ID: "other", Version: "v1"}
		replayCall(t, h, post, "", scope, 404, nil)
		delete(scope, "report")
		replayCall(t, h, post, "", scope, 200, nil)
		if _, err := db.Exec("UPDATE artifacts SET expires_at=now()-interval '1 day' WHERE file_id=$1", first.Ref.ID); err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}
	t.Run("restart", func(t *testing.T) {
		h, db := replayService(t, settings)
		var page struct{ Items []asset }
		replayCall(t, h, path+"&offset=0", "", nil, 200, &page)
		if len(page.Items) != 3 || page.Items[0].Availability != "past_retention" || page.Items[0].Retained || !page.Items[1].Retained || !page.Items[2].Retained {
			t.Fatalf("restored %+v", page)
		}
		var row struct{ Artifact asset }
		base := run + "/evidence/file-two"
		replayCall(t, h, base, "", nil, 200, &row)
		if row.Artifact.Ref != second.Ref || !row.Artifact.Retained || row.Artifact.Expires != nil {
			t.Fatalf("evidence: %+v", row)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/"+base+"/content", nil))
		if w.Code != 200 || w.Body.String() != "two" {
			t.Fatalf("download %d %s", w.Code, w.Body.String())
		}
		for _, tc := range []struct {
			state string
			code  int
		}{{"cleanup_pending", 409}, {"expired", 410}} {
			if _, err := db.Exec("UPDATE artifacts SET availability=$1 WHERE file_id=$2 AND version=3", tc.state, third.Ref.ID); err != nil {
				t.Fatal(err)
			}
			replayCall(t, h, post, "", map[string]any{"ref": third.Ref, "project_id": "shop"}, tc.code, nil)
		}
	})
}
