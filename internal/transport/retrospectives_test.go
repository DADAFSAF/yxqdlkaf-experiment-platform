package transport

import (
	"context"

	"io"

	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

type reviewEvidence struct {
	RunEvidenceSource
	file persistence.IndexedArtifact
}

func (s *reviewEvidence) FindEvidence(_ context.Context, run, id string, report *contract.Ref) (persistence.RunEvidence, error) {
	if run != "run" || id != "evidence" || report == nil || report.ID != "report" || report.Version != "v1" {
		return persistence.RunEvidence{}, artifact.ErrNotIndexed
	}
	return persistence.RunEvidence{Artifact: &s.file}, nil
}

func TestReviewDownloadChecksCurrentFileAndKeepsPublishedResult(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := artifact.OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	body, err := store.Publish(ctx, strings.NewReader("private body"), 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := &reviewEvidence{}
	source.file.Body = body
	source.file.Ref = contract.Ref{ID: "sample", Version: "1"}
	source.file.Availability = "available"
	queries := evidenceQueries{source: source, open: func(ctx context.Context, file persistence.IndexedArtifact) (io.ReadCloser, error) {
		return store.OpenVerified(ctx, file.Body)
	}}
	rev := retrospective.Revision{Version: "v2", Draft: retrospective.Draft{ID: "review", Source: "agent", Notes: retrospective.Notes{
		Title: "Bearer example", Facts: "公开事实\nhttps://private.example/file?token=secret\n张三@example.com",
		Hypothesis: "C:\\private\\file", Improvements: "www.private.example", FollowUp: "验证恢复",
	}}}
	report := retrospective.Report{Reference: retrospective.Reference{RunID: "run", ReportID: "report", Version: "v1"}, Rule: "test-v1", Result: evaluation.Result{
		Dimensions: []evaluation.Dimension{{Name: "effect", Status: "passed"}},
		Evidence:   []evaluation.EvidenceResult{{Evidence: evaluation.Evidence{ID: "evidence", File: source.file.Ref}, Status: "verified"}},
	}}
	check := func(current string) {
		t.Helper()
		output := retrospective.Markdown(rev, []retrospective.Report{report}, func(ref retrospective.Reference, item evaluation.Evidence) string {
			return queries.currentAvailability(ctx, ref, item)
		})
		for _, part := range []string{"v2", "v1", "公开事实", "验证恢复", "passed", "verified", "导出时 " + current} {
			if !strings.Contains(output, part) {
				t.Fatalf("missing %q in %s", part, output)
			}
		}
		for _, part := range []string{"private", "example", "secret", "Bearer", "张三"} {
			if strings.Contains(output, part) {
				t.Fatalf("leaked %q", part)
			}
		}
	}
	check("可用")
	source.file.ExpiredForNewUse = true
	check("已到期，删除未确认")
	for state, want := range map[artifact.Availability]string{
		artifact.CleanupPending: "清理中，删除未确认",
		artifact.Expired:        "已到期并删除",
		artifact.Excluded:       "未纳入本恢复点",
	} {
		source.file.Availability = string(state)
		check(want)
	}
	source.file.Availability = "available"
	source.file.ExpiredForNewUse = false
	source.file.Ref.Version = "2"
	check("暂不可核验")
	source.file.Ref.Version = "1"
	path := filepath.Join(root, "objects", body.Key+".body")
	if err := os.WriteFile(path, []byte("changed body"), 0600); err != nil {
		t.Fatal(err)
	}
	check("损坏")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("缺失")
}
