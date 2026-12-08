package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestCuratorConfigAccessGuard walks every non-test Go source file in the enkeep-memory module
// and enforces the single Curator.cfgMu configuration synchronization mechanism:
//  1. Selector accesses to .Cfg (field reads/writes, &x.Cfg, whole-struct copies/passes,
//     method values x.Cfg.M) are forbidden outside the explicit file+function whitelist.
//     Construction-time struct literals (&curate.Curator{Cfg: ...}) are KeyValueExpr nodes
//     rather than SelectorExpr nodes and remain allowed.
//  2. References to .cfgMu are forbidden outside Curator.Config and Curator.UpdateConfig so
//     cfgMu stays a strict leaf lock with no nested RLock helpers.
//  3. Callbacks passed to UpdateConfig must not call Config/cfg/Lock/RLock directly.
func TestCuratorConfigAccessGuard(t *testing.T) {
	allowedCfg := map[string]bool{
		"internal/curate/curator.go:(*Curator).Config":       true,
		"internal/curate/curator.go:(*Curator).UpdateConfig": true,
	}
	allowedCfgMu := map[string]bool{
		"internal/curate/curator.go:(*Curator).Config":       true,
		"internal/curate/curator.go:(*Curator).UpdateConfig": true,
	}
	seenCfg := map[string]bool{}
	seenCfgMu := map[string]bool{}

	fset := token.NewFileSet()
	var violations []string
	var scanned int

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		scanned++
		rel := filepath.ToSlash(path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}
		for _, decl := range file.Decls {
			scope := "<package-init>"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				scope = formatFuncDeclName(fn)
			}
			key := rel + ":" + scope
			ast.Inspect(decl, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.SelectorExpr:
					switch node.Sel.Name {
					case "Cfg":
						if allowedCfg[key] {
							seenCfg[key] = true
						} else {
							pos := fset.Position(node.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d (%s): direct .Cfg selector access outside whitelist; use c.Config()/a.cfg() or c.UpdateConfig(fn)", rel, pos.Line, scope))
						}
					case "cfgMu":
						if allowedCfgMu[key] {
							seenCfgMu[key] = true
						} else {
							pos := fset.Position(node.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d (%s): direct .cfgMu access outside Curator.Config/UpdateConfig", rel, pos.Line, scope))
						}
					}
				case *ast.CallExpr:
					sel, ok := node.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "UpdateConfig" || len(node.Args) != 1 {
						return true
					}
					lit, ok := node.Args[0].(*ast.FuncLit)
					if !ok {
						return true
					}
					ast.Inspect(lit.Body, func(inner ast.Node) bool {
						call, ok := inner.(*ast.CallExpr)
						if !ok {
							return true
						}
						if csel, ok := call.Fun.(*ast.SelectorExpr); ok {
							switch csel.Sel.Name {
							case "Config", "cfg", "Lock", "RLock", "TryLock", "TryRLock":
								pos := fset.Position(call.Pos())
								violations = append(violations, fmt.Sprintf("%s:%d (%s): forbidden %s() call inside UpdateConfig callback (leaf-lock violation)", rel, pos.Line, scope, csel.Sel.Name))
							}
						}
						return true
					})
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
	if scanned == 0 {
		t.Fatal("guard scanned 0 non-test Go files")
	}
	for k := range allowedCfg {
		if !seenCfg[k] {
			t.Errorf("stale Cfg whitelist entry %q (no matching selector found)", k)
		}
	}
	for k := range allowedCfgMu {
		if !seenCfgMu[k] {
			t.Errorf("stale cfgMu whitelist entry %q (no matching selector found)", k)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("config access guard found %d violation(s):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

func formatFuncDeclName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	return "(" + formatReceiverExpr(fn.Recv.List[0].Type) + ")." + fn.Name.Name
}

func formatReceiverExpr(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return "*" + formatReceiverExpr(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return formatReceiverExpr(t.X)
	case *ast.IndexListExpr:
		return formatReceiverExpr(t.X)
	default:
		return fmt.Sprintf("%T", expr)
	}
}
