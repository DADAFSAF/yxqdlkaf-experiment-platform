package main

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestReadCannotReachExecution(t *testing.T) {
	for _, tc := range []struct {
		action string
		denied bool
	}{
		{"r.Stored()", false}, {"r.Reconcile()", true}, {"r.Cancel()", true}, {"r.Start()", true},
	} {
		src := `package transport
import "net/http"
type bridge interface{ Stored(); Reconcile(); Cancel(); Start() }
func bind(mux *http.ServeMux,r bridge){
 read:=func(w http.ResponseWriter,q *http.Request){helper(r)}
 mux.HandleFunc("GET /api/v3/runs/{id}",read)
 mux.HandleFunc("POST /api/v3/runs/{id}/reconcile",func(w http.ResponseWriter,q *http.Request){r.Reconcile()})
}
func helper(r bridge){` + tc.action + "}"
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, "route.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		f := newFacts()
		if err := inspect(set, importer.Default(), prefix+"transport", []*ast.File{file}, f); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(f.violations(), " ")
		if (got != "") != tc.denied || tc.denied && (!strings.Contains(got, "GET /api/v3/runs") || !strings.Contains(got, "helper")) {
			t.Errorf("%s: %s", tc.action, got)
		}
	}
}

func TestPrepareAndWithdrawalCannotStartExternalWork(t *testing.T) {
	for _, tc := range []struct {
		root, target string
		blocked      bool
	}{
		{"(provider.Adapter).Prepare", "(contract.Builder).Translate", false},
		{"(provider.Adapter).Prepare", "(executor.StartPool).Start", true},
		{"(*dispatch.Dispatcher).WithdrawReservation", "(contract.ReservationController).WithdrawReservation", false},
		{"(*dispatch.Dispatcher).WithdrawReservation", "(contract.Controller).Stop", true},
		{"(*dispatch.Dispatcher).WithdrawReservation", "(executor.StartPool).Acquire", true},
	} {
		f := newFacts()
		f.edges[tc.root+" -> provider.helper"] = "a.go:1"
		f.edges["provider.helper -> "+tc.target] = "b.go:4"
		if (len(f.violations()) != 0) != tc.blocked {
			t.Errorf("%+v %v", tc, f.bad)
		}
	}
}
func TestDifferenceShowsAffectedConsumers(t *testing.T) {
	before, after := newFacts(), newFacts()
	for _, f := range []*facts{before, after} {
		f.edges["GET /api/v3/runs -> transport.read"] = "a.go:2"
		f.edges["transport.read -> transport.helper"] = "a.go:4"
		f.edges["transport.helper -> transport.read"] = "a.go:7"
	}
	after.edges["transport.helper -> runtime.Reconcile"] = "a.go:6"
	delta := changes(before, after)
	if len(delta) != 1 || !strings.Contains(delta[0], "GET /api/v3/runs -> transport.read -> transport.helper") {
		t.Fatal(delta)
	}
}

func TestReadCannotOpenEvidenceDirectly(t *testing.T) {
	for _, action := range []string{"_ = storage.ErrNotExist", "_,_ = storage.ReadFile(path)"} {
		set := token.NewFileSet()
		src := `package transport; import storage "os";func download(path string){helper(path)};func helper(path string){` + action + "}"
		file, err := parser.ParseFile(set, "download.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		f := newFacts()
		if err := inspect(set, importer.Default(), prefix+"transport", []*ast.File{file}, f); err != nil {
			t.Fatal(err)
		}
		report := strings.Join(f.violations(), " ")
		if strings.Contains(action, "ReadFile") != strings.Contains(report, "EXP-03") {
			t.Fatal(report)
		}
	}
}
