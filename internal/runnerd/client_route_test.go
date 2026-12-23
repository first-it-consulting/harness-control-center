package runnerd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// Every call must log a route constant - "/v1/jobs/{id}" - and never a path
// with a real id in it. The type makes a raw string a compile error, but a
// hand-built constant would slip through; this reads the source and checks
// the argument is one of the declared route constants.
func TestEveryDoCallPassesARoute(t *testing.T) {
	fset := token.NewFileSet()
	routes := map[string]bool{}
	files := []string{}
	for _, name := range []string{"client.go", "credentials.go", "plugins.go", "settings.go", "tools.go"} {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
		ast.Inspect(f, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, nm := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				ce, ok := vs.Values[i].(*ast.CallExpr) // route("/v1/...")
				if !ok {
					continue
				}
				fn, ok := ce.Fun.(*ast.Ident)
				if !ok || fn.Name != "route" {
					continue
				}
				routes[nm.Name] = true
				if lit, ok := ce.Args[0].(*ast.BasicLit); ok {
					v, _ := strconv.Unquote(lit.Value)
					if !strings.HasPrefix(v, "/v1/") {
						t.Errorf("route %s = %q, want a /v1/ pattern", nm.Name, v)
					}
				}
			}
			return true
		})
	}
	if len(routes) < 20 {
		t.Fatalf("only %d route constants found", len(routes))
	}
	calls := 0
	for _, file := range files {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "do" || len(ce.Args) != 6 {
				return true
			}
			calls++
			id, ok := ce.Args[2].(*ast.Ident)
			if !ok || !routes[id.Name] {
				t.Errorf("%s: do() at line %d must pass a route constant, got %s",
					file, fset.Position(ce.Pos()).Line, ce.Args[2])
			}
			return true
		})
	}
	if calls < 30 {
		t.Errorf("only %d do() calls found; the walk is broken", calls)
	}
}

// A route pattern with a variable part must show it as a placeholder.
func TestRoutePatternsUsePlaceholders(t *testing.T) {
	for _, rt := range []route{routeJob, routeJobCancel, routeJobSession, routeJobRevoke,
		routeJobMessages, routeJobEnd, routeSchedule, routeScheduleAction, routeApproval,
		routeKeptImages, routeKeptImage, routeImageHold, routePlugin} {
		if !strings.Contains(string(rt), "{") {
			t.Errorf("route %q has a variable part without a {placeholder}", rt)
		}
		if strings.ContainsAny(strings.TrimPrefix(string(rt), "/v1"), "0123456789") {
			t.Errorf("route %q looks like it holds a real id", rt)
		}
	}
}
