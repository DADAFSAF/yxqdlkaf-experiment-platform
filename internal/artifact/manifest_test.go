package artifact

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"testing"
)

func TestReportedRowsBoundToPublication(t *testing.T) {
	n := 10
	rec := Record{Kind: contract.Ref{ID: "comparison-jsonl", Version: "v1"}}
	rec.Body.SizeBytes = 137
	digest, err := publicationDigest(PublicationSpec{Kind: rec.Kind, ReportedRows: &n}, rec.Body.Integrity)
	if err != nil {
		t.Fatal(err)
	}
	rec.RequestDigest = digest
	if !VerifyReportedRows(rec, 10) || VerifyReportedRows(rec, 7) {
		t.Fatal("manifest count not bound to publication")
	}
	rec.Body.SizeBytes++
	if VerifyReportedRows(rec, 10) {
		t.Fatal("other body accepted")
	}
}
