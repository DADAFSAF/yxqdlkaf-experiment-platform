package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"

	"go/importer"
	"strings"
	"testing"
)

func TestSameImportsDifferentCalls(t *testing.T) {
	for _, tt := range []struct {
		body    string
		blocked bool
	}{
		{"_ = e.ErrNotFound", false},
		{"e.Command(\"tool\")", true},
		{"start:=e.Command;start(\"tool\")", true},
	} {
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, "helper.go", "package capability;import e \"os/exec\";func Cancel(){helper()};func helper(){"+tt.body+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		facts := newFacts()
		err = inspect(set, importer.Default(), prefix+"capability", []*ast.File{f}, facts)
		if err != nil {
			t.Fatal(err)
		}
		paths := facts.violations()
		if (len(paths) > 0) != tt.blocked || tt.blocked && !strings.Contains(strings.Join(paths, " "), "Cancel") {
			t.Fatalf("%s: %v", tt.body, paths)
		}
	}
}
func TestLayers(t *testing.T) {
	if forbidden("provider", "executor") || !forbidden("planner", "executor") || !forbidden("dispatch", "persistence") {
		t.Fatal("wrong layer policy")
	}
}

func TestHeaderReadAndClientSend(t *testing.T) {
	for _, action := range []string{"http.Header{}.Get(\"x\")", "http.DefaultClient.Get(\"url\")"} {
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, "endpoint.go", "package provider;import \"net/http\";func call(){"+action+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		f := newFacts()
		if err := inspect(set, importer.Default(), prefix+"provider", []*ast.File{file}, f); err != nil {
			t.Fatal(err)
		}
		if (len(f.bad) > 0) != strings.Contains(action, "Client") {
			t.Fatalf("%s %v", action, f.bad)
		}
	}
}
func TestBindingDiff(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "catalog"), 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := func(executor string) *facts {
		if err := os.WriteFile(filepath.Join(dir, "catalog", "item.yaml"), []byte("kind: Provider\nmetadata: {id: demo, version: v1}\nspec: {executor: "+executor+"}"), 0600); err != nil {
			t.Fatal(err)
		}
		f := newFacts()
		if err := bindings(dir, f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	before := snapshot("local")
	if len(changes(before, snapshot("local"))) != 0 || len(changes(before, snapshot("remote"))) != 2 {
		t.Fatal("incorrect binding diff")
	}
}

func TestOriginalDispatcherRequired(t *testing.T) {
	for _, tt := range []struct{ from, to, name, want string }{
		{"runtime", "dispatch", "Control", ""},
		{"runtime", "provider", "Control", "EXP-02"},
		{"runtime/recovery", "executor/process", "Stop", "EXP-02"},
		{"dispatch", "persistence", "Accept", "EXP-04"},
		{"provider", "executor", "Start", ""},
	} {
		pkg := types.NewPackage(prefix+tt.to, "test")
		fn := types.NewFunc(token.NoPos, pkg, tt.name, types.NewSignatureType(nil, nil, nil, nil, nil, false))
		if got := rule(tt.from, fn); got != tt.want {
			t.Fatalf("%+v: got %s", tt, got)
		}
	}
	if !privateSibling("capability/load", "capability/generate/private") || privateSibling("capability/load", "capability/load/private") {
		t.Fatal("capability scope")
	}
}
