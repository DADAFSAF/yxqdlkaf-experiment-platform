package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestScriptCopySource(t *testing.T) {
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64))
	type receipt struct {
		Ref        contract.Ref
		CopiedFrom *persistence.ScriptSource `json:"copied_from"`
	}
	const path = "project-scripts?project_id=shop"
	const content = "print('second')"
	body := []byte("print('modified')")
	var original, copy receipt
	var source string
	t.Run("publish", func(t *testing.T) {
		h, _ := replayService(t, settings)
		replayCall(t, h, path, "first", []byte("print(1)"), 201, &original)
		appendPath := path + "&file_id=" + original.Ref.ID
		replayCall(t, h, appendPath, "second", []byte(content), 201, nil)
		source = "&source_file_id=" + original.Ref.ID + "&source_version=2"
		for _, bad := range []string{
			appendPath + source, path + "&source_version=1", path + source + "&source_version=2",
			path + source + "x", path + source + "0000000000000000000000", "load-datasets?project_id=shop" + source,
		} {
			replayCall(t, h, bad, "invalid", body, 400, nil)
		}
		replayCall(t, h, "project-scripts?project_id=other"+source, "foreign", body, 404, nil)
		replayCall(t, h, path+source+"0", "missing", body, 404, nil)
		var template receipt
		replayCall(t, h, "parameter-templates?project_id=shop", "template", []byte("{}"), 201, &template)
		replayCall(t, h, path+"&source_file_id="+template.Ref.ID+"&source_version=1", "invalid-type", body, 404, nil)
		checkInterruptedCopy(t, h, path+source)
		replayCall(t, h, path+source, "copy", body, 201, &copy)
		want := persistence.ScriptSource{
			Ref:  contract.Ref{ID: original.Ref.ID, Version: "2"},
			Name: "sample.py", SizeBytes: int64(len(content)),
		}
		if copy.Ref.ID == original.Ref.ID || copy.Ref.Version != "1" || copy.CopiedFrom == nil || *copy.CopiedFrom != want {
			t.Fatalf("wrong source: %+v", copy)
		}
		replayCall(t, h, appendPath, "third", []byte("print(3)"), 201, nil)
	})
	if t.Failed() {
		return
	}
	t.Run("restart", func(t *testing.T) {
		h, db := replayService(t, settings)
		var listing struct {
			Items        []receipt
			TracksSource bool `json:"script_copy_source_enabled"`
		}
		replayCall(t, h, path+"&offset=0", "", nil, 200, &listing)
		if !listing.TracksSource {
			t.Fatal("source tracking not advertised")
		}
		if len(listing.Items) != 4 {
			t.Fatalf("unexpected script count: %d", len(listing.Items))
		}
		found := false
		for _, row := range listing.Items {
			if row.Ref == copy.Ref {
				found = true
				if row.CopiedFrom == nil || *row.CopiedFrom != *copy.CopiedFrom {
					t.Fatal("source changed after restart")
				}
			} else if row.Ref.ID != original.Ref.ID || row.CopiedFrom != nil {
				t.Fatalf("unexpected lineage: %+v", row)
			}
		}
		if !found {
			t.Fatal("copy missing from listing")
		}
		checkDownload := func(ref contract.Ref, want string) {
			t.Helper()
			url := "/api/v3/project-scripts/" + ref.ID + "/versions/" + ref.Version + "?project_id=shop"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
			if w.Code != http.StatusOK || w.Body.String() != want {
				t.Fatalf("incorrect script download for %+v, status %d", ref, w.Code)
			}
		}
		checkDownload(copy.CopiedFrom.Ref, content)
		checkDownload(copy.Ref, string(body))
		replayCall(t, h, path, "copy", body, 409, nil)
		replayCall(t, h, path+strings.TrimSuffix(source, "2")+"1", "copy", body, 409, nil)
		if _, err := db.ExecContext(t.Context(), "UPDATE artifacts SET availability='missing' WHERE file_id=$1 AND version=2", original.Ref.ID); err != nil {
			t.Fatal(err)
		}
		replayCall(t, h, path+source, "new-copy", body, 409, nil)
		checkDownload(copy.Ref, string(body))
		var retry receipt
		replayCall(t, h, path+source, "copy", body, 201, &retry)
		if retry.Ref != copy.Ref || retry.CopiedFrom == nil || *retry.CopiedFrom != *copy.CopiedFrom {
			t.Fatal("retry lost original receipt")
		}
	})
}

// Interrupt an in-flight upload after the handler accepts the first byte.
// The next complete upload must still be able to use the same key.
func checkInterruptedCopy(t *testing.T, h http.Handler, path string) {
	t.Helper()
	reader, writer := io.Pipe()
	defer writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v3/"+path, reader)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Idempotency-Key", "copy")
	done := make(chan int, 1)
	go func() {
		defer reader.Close()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		done <- w.Code
	}()
	if _, err := writer.Write([]byte("p")); err != nil {
		t.Fatal(err)
	}
	replayCall(t, h, path, "copy", []byte("print(0)"), http.StatusTooManyRequests, nil)
	writer.CloseWithError(context.DeadlineExceeded)
	if status := <-done; status != http.StatusServiceUnavailable {
		t.Fatalf("interrupted upload got %d", status)
	}
}
