package main

import (
	"go/ast"
	"go/constant"
	"go/types"
	"sort"
	"strings"
)

// Link each registered handler separately. Registering a POST beside a GET
// does not give the GET access to the POST's closure.
func (f *facts) routes(files []*ast.File, info *types.Info, location func(ast.Node) string) {
	aliases := map[types.Object][]ast.Expr{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			var lhs, rhs []ast.Expr
			switch x := n.(type) {
			case *ast.AssignStmt:
				lhs, rhs = x.Lhs, x.Rhs
			case *ast.ValueSpec:
				for _, v := range x.Names {
					lhs = append(lhs, v)
				}
				rhs = x.Values
			default:
				return true
			}
			if len(lhs) == len(rhs) {
				for i, expr := range lhs {
					if id, ok := expr.(*ast.Ident); ok {
						obj := info.ObjectOf(id)
						if obj != nil {
							aliases[obj] = append(aliases[obj], rhs[i])
						}
					}
				}
			}
			return true
		})
	}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 2 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			name := info.Types[c.Args[0]].Value
			route := ""
			if name != nil && name.Kind() == constant.String {
				route = constant.StringVal(name)
			} else {
				// A project file collection has a parameterized prefix.
				if x, ok := c.Args[0].(*ast.BinaryExpr); ok {
					var left ast.Expr = x.X
					for {
						b, ok := left.(*ast.BinaryExpr)
						if !ok {
							break
						}
						left = b.X
					}
					if v := info.Types[left].Value; v != nil && v.Kind() == constant.String {
						route = constant.StringVal(v) + "*"
					}
				}
			}
			if route == "" {
				f.bad["unresolved route -> "+location(c)] = "EXP-02"
				f.edges["unresolved route -> "+location(c)] = location(c)
				return true
			}
			seen := map[types.Object]bool{}
			var trace func(ast.Expr)
			trace = func(expr ast.Expr) {
				ast.Inspect(expr, func(node ast.Node) bool {
					id, ok := node.(*ast.Ident)
					if !ok {
						return true
					}
					obj := info.Uses[id]
					if obj == nil || seen[obj] {
						return true
					}
					seen[obj] = true
					if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil && strings.HasPrefix(fn.Pkg().Path(), prefix) {
						f.edges[route+" -> "+symbol(fn)] = location(id)
					}
					for _, next := range aliases[obj] {
						trace(next)
					}
					return true
				})
			}
			trace(c.Args[1])
			return true
		})
	}
}

func protected(name string) bool {
	_, method := splitSymbol(name)
	switch method {
	case "AcquireSlot", "Claim", "Reserve", "SubmitChecked", "InspectGet", "Launch", "Run", "Start", "Stop", "StopDuringOutage", "Submit", "Execute", "Cancel", "Reconcile", "Inspect", "Control", "Recover", "Sweep", "Authorize", "AuthorizeReserved", "Acquire", "WithdrawReservation", "RequestCancellation", "ReleaseRecovered", "CleanRecovered", "RecordCall", "RecordReceipt", "Accept", "CompleteTrafficRun", "CompleteTrafficStep", "MarkTrafficStepStarted", "BeginReview", "Reassess", "Dispatch", "Wake":
		return true
	}
	return false
}

func splitSymbol(s string) (string, string) {
	pos := strings.LastIndexByte(s, '.')
	if pos < 0 {
		return "", s
	}
	return s[:pos], s[pos+1:]
}

func originKind(name string) string {
	if strings.HasPrefix(name, "GET ") || strings.HasPrefix(name, "HEAD ") {
		return "read"
	}
	owner, method := splitSymbol(name)
	owner = strings.TrimLeft(owner, "(*")
	switch {
	case strings.HasPrefix(owner, "provider.") || strings.HasPrefix(owner, "dispatch.") || owner == "provider" || owner == "dispatch":
		switch method {
		case "Prepare", "PrepareSpec", "PrepareRequest":
			return "prepare"
		case "WithdrawReservation":
			return "withdraw"
		}
	}
	return ""
}

func (f *facts) checkPaths() {
	next := map[string][]string{}
	roots := map[string]bool{}
	for edge := range f.edges {
		a, b, ok := strings.Cut(edge, " -> ")
		if !ok || strings.HasPrefix(a, "import ") {
			continue
		}
		next[a] = append(next[a], b)
		if originKind(a) != "" {
			roots[a] = true
		}
	}
	for a := range next {
		sort.Strings(next[a])
	}
	for root := range roots {
		seen := map[string]bool{root: true}
		queue := []string{root}
		path := map[string]string{root: root}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dest := range next[cur] {
				if seen[dest] {
					continue
				}
				seen[dest] = true
				path[dest] = path[cur] + " -> " + dest
				edge := cur + " -> " + dest
				_, action := splitSymbol(dest)
				gate := originKind(root)
				blocked := protected(dest) || f.bad[edge] != ""
				if gate == "withdraw" && action == "WithdrawReservation" {
					blocked = false
				}
				if gate == "prepare" && strings.HasPrefix(strings.TrimLeft(dest, "(*"), "executor.") {
					blocked = true
				}
				if blocked {
					key := path[dest]
					f.bad[key] = "EXP-02 " + gate + " reaches execution"
					f.edges[key] = f.edges[edge]
					continue
				}
				queue = append(queue, dest)
			}
		}
	}
}

// For each changed reference show one shortest path from each affected
// handler or runtime entry point. Cycles in helper calls are visited once.
func (f *facts) impact(edge string) string {
	start, _, ok := strings.Cut(edge, " -> ")
	if !ok || strings.HasPrefix(start, "import ") {
		return ""
	}
	reverse := map[string][]string{}
	for k := range f.edges {
		a, b, ok := strings.Cut(k, " -> ")
		if ok && !strings.Contains(b, " -> ") {
			reverse[b] = append(reverse[b], a)
		}
	}
	queue := []string{start}
	paths := map[string]string{start: start}
	var routes []string
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		_, action := splitSymbol(n)
		if strings.Contains(n, " /api/") || action == "Submit" || action == "Sweep" || action == "Cancel" || action == "Reconcile" || action == "scheduleSteps" {
			routes = append(routes, paths[n])
		}
		sort.Strings(reverse[n])
		for _, parent := range reverse[n] {
			if _, ok := paths[parent]; ok {
				continue
			}
			paths[parent] = parent + " -> " + paths[n]
			queue = append(queue, parent)
		}
	}
	if len(routes) == 0 {
		return ""
	}
	sort.Strings(routes)
	return " affected=" + strings.Join(routes, " | ")
}
