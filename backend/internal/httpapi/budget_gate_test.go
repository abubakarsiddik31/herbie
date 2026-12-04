package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryRunCallSiteIsGated fails when a function starts an agent run
// (Run, RunDeferred, runTurn, compareModel) without admitting it first. The
// two allowlisted executors are gated by every caller, which this test
// also checks because their callers are themselves trigger names.
func TestEveryRunCallSiteIsGated(t *testing.T) {
	triggers := map[string]bool{"Run": true, "RunDeferred": true, "runTurn": true, "compareModel": true}
	executors := map[string]bool{"runTurn": true, "compareModel": true}
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var offenders []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || executors[fn.Name.Name] {
				continue
			}
			var starts, gates bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if triggers[sel.Sel.Name] {
						starts = true
					}
					if sel.Sel.Name == "admit" || sel.Sel.Name == "admitRun" {
						gates = true
					}
				}
				return true
			})
			if starts && !gates {
				offenders = append(offenders, f+": "+fn.Name.Name)
			}
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("run call sites without s.admit/s.admitRun: %v", offenders)
	}
}
