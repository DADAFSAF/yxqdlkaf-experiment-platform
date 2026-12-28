// Command architecture checks production imports and statically resolved
// function references. Interface dispatch is verified by runtime tests.
package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const prefix = "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/"

type facts struct {
	edges   map[string]string
	bad     map[string]string
	callers map[string]map[string]bool
}

func newFacts() *facts {
	return &facts{map[string]string{}, map[string]string{}, map[string]map[string]bool{}}
}

func layer(path string) string { part, _, _ := strings.Cut(path, "/"); return part }

func forbidden(from, to string) bool {
	from, to = layer(from), layer(to)

	switch from {
	case "dispatch", "executor", "provider":
		return to == "runtime" || to == "persistence" || to == "transport" || to == "bootstrap" || from == "dispatch" && (to == "provider" || to == "executor") || from == "executor" && to == "provider"
	case "capability", "scenario", "planner", "catalog", "transport", "evaluation", "retrospective", "persistence", "contract", "common", "dataset", "artifact":
		return to == "provider" || to == "executor" || to == "dispatch" || to == "bootstrap" || to == "runtime" && from != "transport"
	case "runtime":
		return to == "transport" || to == "bootstrap"
	}
	return false
}

func privateSibling(from, to string) bool {
	left, right := strings.Split(from, "/"), strings.Split(to, "/")
	return len(left) > 1 && len(right) > 1 && left[0] == "capability" && right[0] == left[0] && left[1] != right[1]
}

func symbol(fn *types.Func) string {
	return strings.ReplaceAll(fn.FullName(), prefix, "")
}

func rule(from string, fn *types.Func) string {
	from = layer(from)
	path, name := fn.Pkg().Path(), fn.Name()
	if strings.HasPrefix(path, prefix) {
		path = prefix + layer(strings.TrimPrefix(path, prefix))
	}
	if from != "executor" && from != "instance" {
		switch path {
		case "syscall":
			if name == "Exec" || name == "ForkExec" || name == "StartProcess" {
				return "EXP-03"
			}
		case "os/exec":
			if name != "LookPath" {
				return "EXP-03"
			}
		case "os":
			if name == "StartProcess" || from != "artifact" && (name == "Open" || name == "OpenRoot" || name == "ReadFile" || name == "OpenFile") {
				return "EXP-03"
			}
		case "io/fs", "io/ioutil":
			if from != "artifact" && from != "catalog" && name == "ReadFile" {
				return "EXP-03"
			}
		case "net/http":
			if from == "transport" && (name == "ServeFile" || name == "ServeFileFS" || name == "FileServer") {
				return "EXP-03"
			}
			if recv := fn.Type().(*types.Signature).Recv(); recv != nil && !strings.Contains(recv.Type().String(), "net/http.Client") && name != "RoundTrip" {
				return ""
			}
			switch name {
			case "Do", "Get", "Post", "PostForm", "Head", "RoundTrip":
				return "EXP-03"
			}
		case "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go":
			switch name {
			case "Submit", "Get", "Cancel", "NewClient":
				return "EXP-03"
			}
		case "net":
			if strings.HasPrefix(name, "Dial") {
				return "EXP-03"
			}
		}
	}
	if from == "runtime" || from == "bootstrap" {
		if path == prefix+"executor" || path == prefix+"provider" {
			switch name {
			case "Control", "CleanRecovered", "ReleaseRecovered", "StopDuringOutage", "Start", "Stop", "Inspect", "Cancel", "Recover", "WithdrawReservation", "Run", "Execute", "Submit", "Kill":
				return "EXP-02"
			}
		}
	}
	if from == "dispatch" || from == "provider" || from == "executor" {
		switch name {
		case "CompleteTrafficRun", "CompleteTrafficStep", "RecordStepWindow", "MarkTrafficStepStarted", "RecordStepReady", "RequestCancellation", "ResolveAdmission", "AcceptRun", "AdvanceStep", "ScheduleSteps":
			return "EXP-04"
		}
		if path == prefix+"runtime" || path == prefix+"persistence" {
			return "EXP-04"
		}
	}
	return ""
}

func inspect(set *token.FileSet, imp types.Importer, path string, files []*ast.File, f *facts) error {
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	cfg := types.Config{Importer: imp}
	if _, err := cfg.Check(path, set, files, info); err != nil {
		return err
	}
	from := strings.TrimPrefix(path, prefix)
	location := func(n ast.Node) string {
		pos := set.Position(n.Pos())
		return fmt.Sprintf("%s/%s:%d", from, filepath.Base(pos.Filename), pos.Line)
	}
	if layer(from) == "transport" {
		f.routes(files, info, location)
	}
	for _, file := range files {
		for _, i := range file.Imports {
			to, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(to, prefix) {
				continue
			}
			to = strings.TrimPrefix(to, prefix)
			edge := "import " + from + " -> " + to
			f.edges[edge] = location(i)
			if forbidden(from, to) || privateSibling(from, to) {
				f.bad[edge] = "EXP-01"
			}
		}
		for _, decl := range file.Decls {
			caller := from + ".init"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				if fd.Body == nil {
					continue
				}
				caller = symbol(info.Defs[fd.Name].(*types.Func))
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				id, ok := node.(*ast.Ident)
				if !ok {
					return true
				}
				fn, ok := info.Uses[id].(*types.Func)
				if !ok || fn.Pkg() == nil {
					return true
				}
				code := rule(from, fn)
				if code == "" && !strings.HasPrefix(fn.Pkg().Path(), prefix) {
					return true
				}
				target := symbol(fn)
				edge := caller + " -> " + target
				f.edges[edge] = location(id)
				if code != "" {
					f.bad[edge] = code
				}
				if f.callers[target] == nil {
					f.callers[target] = map[string]bool{}
				}
				f.callers[target][caller] = true
				return true
			})
		}
	}
	return nil
}

func (f *facts) violations() []string {
	f.checkPaths()
	var out []string
	for edge, code := range f.bad {
		root, _, _ := strings.Cut(edge, " -> ")
		seen := map[string]bool{root: true}
		queue := []string{root}
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			for parent := range f.callers[n] {
				if !seen[parent] {
					seen[parent] = true
					queue = append(queue, parent)
				}
			}
		}
		var affected []string
		for n := range seen {
			if n != root {
				affected = append(affected, n)
			}
		}
		sort.Strings(affected)
		out = append(out, fmt.Sprintf("%s %s %s callers=%v", code, f.edges[edge], edge, affected))
	}
	sort.Strings(out)
	return out
}
