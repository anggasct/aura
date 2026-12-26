package agent

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoWildcardLenToolsOutsideEffectiveToolsPolicyHelper(t *testing.T) {
	t.Parallel()

	internalRoot := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var violations []string

	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(internalRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if !isStaticToolsAuditTarget(relSlash) {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte("len(")) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}

		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				return true
			}
			if relSlash == "platform/agent/definition.go" && (fn.Name.Name == "effectiveToolsPolicy" || fn.Name.Name == "validatePersonaToolsPolicy" || fn.Name.Name == "resolveOverrideTools" || fn.Name.Name == "ListedTools") {
				return false
			}
			if !usesAgentToolsSlice(relSlash, fn) {
				return false
			}
			ast.Inspect(fn.Body, func(inner ast.Node) bool {
				bin, ok := inner.(*ast.BinaryExpr)
				if !ok {
					return true
				}
				if lenToolsZeroComparison(bin) {
					pos := fset.Position(bin.Pos())
					violations = append(violations, relSlash+":"+fn.Name.Name+" at "+pos.String())
				}
				return true
			})
			return false
		})
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("found len(Tools) zero comparisons outside shared EffectiveToolsPolicy helper:\n%s", strings.Join(violations, "\n"))
	}
}

func isStaticToolsAuditTarget(relSlash string) bool {
	return relSlash == "platform/agent/definition.go" ||
		relSlash == "platform/agent/registry.go" ||
		relSlash == "platform/agent/policy.go" ||
		relSlash == "platform/turn/harness/executor.go" ||
		relSlash == "app/modules.go"
}

func usesAgentToolsSlice(relSlash string, fn *ast.FuncDecl) bool {
	if relSlash == "platform/agent/registry.go" || relSlash == "platform/agent/definition.go" || relSlash == "platform/agent/policy.go" {
		return true
	}
	if relSlash == "platform/turn/harness/executor.go" && (fn.Name.Name == "toolsFor" || fn.Name.Name == "exposesExternalTool") {
		return true
	}
	if relSlash == "app/modules.go" && (fn.Name.Name == "EffectiveOwnerTools" || fn.Name.Name == "AllowsTool" || fn.Name.Name == "AllowsReadOperation") {
		return true
	}
	return false
}

func lenToolsZeroComparison(bin *ast.BinaryExpr) bool {
	switch bin.Op {
	case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
	default:
		return false
	}
	return (isLenToolsCall(bin.X) && isZeroLit(bin.Y)) || (isLenToolsCall(bin.Y) && isZeroLit(bin.X))
}

func isLenToolsCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	fnIdent, ok := call.Fun.(*ast.Ident)
	if !ok || fnIdent.Name != "len" {
		return false
	}
	switch arg := call.Args[0].(type) {
	case *ast.SelectorExpr:
		return arg.Sel.Name == "Tools"
	case *ast.Ident:
		return arg.Name == "allowed" || arg.Name == "available"
	default:
		return false
	}
}

func isZeroLit(expr ast.Expr) bool {
	lit, ok := expr.(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == "0"
}
