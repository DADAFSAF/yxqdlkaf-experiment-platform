package provider

import (
	"bytes"
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

// K6ModulesLocal checks the registered single-file JS asset without evaluating
// it. Only k6 modules bundled into the pinned binary may be imported. This is
// dependency validation for approved scripts, not a sandbox for arbitrary JS.
func K6ModulesLocal(script []byte) bool {
	tree, err := js.Parse(parse.NewInputBytes(bytes.Clone(script)), js.Options{})
	if err != nil {
		return false
	}
	check := &moduleCheck{local: true}
	js.Walk(check, tree)
	return check.local
}

type moduleCheck struct{ local bool }

func bundledModule(raw []byte) bool {
	if len(raw) < 3 {
		return false
	}
	name := string(raw[1 : len(raw)-1])
	return name == "k6" || strings.HasPrefix(name, "k6/") && !strings.ContainsAny(name, "\\:") && !strings.Contains(name, "..")
}

func (v *moduleCheck) Enter(node js.INode) js.IVisitor {
	if !v.local {
		return nil
	}
	switch n := node.(type) {
	case *js.ImportStmt:
		v.local = bundledModule(n.Module)
	case *js.ExportStmt:
		v.local = n.Module == nil || bundledModule(n.Module)
	case *js.LiteralExpr:
		v.local = n.TokenType != js.ImportToken
	case *js.CallExpr:
		if fn, ok := n.X.(*js.Var); ok && string(fn.Data) == "require" && len(n.Args.List) == 1 {
			arg, literal := n.Args.List[0].Value.(*js.LiteralExpr)
			v.local = literal && arg.TokenType == js.StringToken && bundledModule(arg.Data)
			return nil
		}
	case *js.Var:
		v.local = string(n.Data) != "require"
	}
	return v
}

func (*moduleCheck) Exit(js.INode) {}
