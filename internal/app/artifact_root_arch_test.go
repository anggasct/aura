package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestArtifactRootArchBanParentEscape(t *testing.T) {
	t.Parallel()
	repoRoot := filepath.Join("..", "..")
	var violations []string
	fset := token.NewFileSet()
	for _, rootDir := range []string{"internal", "cmd"} {
		absRoot := filepath.Join(repoRoot, rootDir)
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			relSlash := filepath.ToSlash(rel)
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			filepathAliases := map[string]bool{}
			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if impPath == "path/filepath" {
					alias := "filepath"
					if imp.Name != nil && imp.Name.Name != "" {
						alias = imp.Name.Name
					}
					filepathAliases[alias] = true
				}
			}
			if len(filepathAliases) == 0 {
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Dir" {
					return true
				}
				pkgIdent, ok := sel.X.(*ast.Ident)
				if !ok || !filepathAliases[pkgIdent.Name] {
					return true
				}
				if label, bad := exprEscapesDataRoot(call.Args[0]); bad {
					pos := fset.Position(call.Pos())
					violations = append(violations, relSlash+":"+strconv.Itoa(pos.Line)+": filepath.Dir("+label+") escapes dataRoot; storage.ResolvePaths returns artifactRoot == dataRoot")
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", rootDir, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("dataRoot parent-escape violations:\n%s", strings.Join(violations, "\n"))
	}
}

func exprEscapesDataRoot(expr ast.Expr) (label string, escapes bool) {
	ast.Inspect(expr, func(n ast.Node) bool {
		if escapes {
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Path" {
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Storage" {
				label = "Storage.Path"
				escapes = true
				return false
			}
			if id, ok := sel.X.(*ast.Ident); ok && strings.EqualFold(id.Name, "storage") {
				label = "storage.Path"
				escapes = true
				return false
			}
		}
		if id, ok := n.(*ast.Ident); ok {
			if strings.EqualFold(id.Name, "artifactRoot") || strings.EqualFold(id.Name, "dataRoot") {
				label = id.Name
				escapes = true
				return false
			}
		}
		return true
	})
	return label, escapes
}
