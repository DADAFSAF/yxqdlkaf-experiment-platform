package scenario

import "testing"

func TestResetSelectionAndCopy(t *testing.T) {
	ref := func(id string) Ref { return Ref{ID: id, Version: "v1"} }
	selection := ResetRequest{Step: "work", Target: ref("api"), Machine: ref("worker"), Scope: ref("root"), Approval: ref("grant")}
	d := Definition{Ref: ref("source"), Name: "test", ProjectID: "first", Reset: &selection,
		Steps: []Step{{ID: "work", Capability: ref("work"), Target: "api"}}}
	if err := d.ValidateDraft(); err != nil {
		t.Fatal(err)
	}
	copied, err := d.CopyToProject(ref("new"), "second")
	if err != nil || copied.Reset != nil || d.Reset == nil {
		t.Fatalf("cross-project reset leaked or source changed: %v", err)
	}
	same, err := d.CopyToProject(ref("new"), "first")
	if err != nil || same.Reset == nil || *same.Reset != selection {
		t.Fatalf("local copy lost reset scope: %v", err)
	}
	same.Reset.Approval.Version = ""
	if same.ValidateDraft() == nil || d.ValidateDraft() != nil {
		t.Fatal("invalid approval accepted or shared with source")
	}
	d.Steps[0].Target = "other"
	if d.ValidateDraft() == nil {
		t.Fatal("accepted reset without matching step target")
	}
}
