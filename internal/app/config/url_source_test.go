package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestNoVersionStringJoinedInAdaptersOrConfig(t *testing.T) {
	t.Parallel()

	dirs := []string{
		filepath.Join("..", "..", "platform", "model"),
		filepath.Join("..", "..", "platform", "imagegen"),
		".",
	}

	fset := token.NewFileSet()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			if filepath.Clean(fullPath) == filepath.Clean(filepath.Join("..", "..", "platform", "model", "url.go")) {
				continue
			}
			file, parseErr := parser.ParseFile(fset, fullPath, nil, 0)
			if parseErr != nil {
				t.Fatalf("ParseFile(%s): %v", fullPath, parseErr)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.BinaryExpr:
					if node.Op != token.ADD {
						return true
					}
					for _, side := range []ast.Expr{node.X, node.Y} {
						if lit, ok := side.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							val, unqErr := strconv.Unquote(lit.Value)
							if unqErr == nil && isJoinedVersionPath(val) {
								pos := fset.Position(lit.Pos())
								t.Errorf("%s:%d joins version string %q directly; use model.NormalizeBaseURL + model.EndpointURL", pos.Filename, pos.Line, val)
							}
						}
					}
				case *ast.CallExpr:
					if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
						if sel.Sel.Name == "Sprintf" && len(node.Args) > 0 {
							if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								val, unqErr := strconv.Unquote(lit.Value)
								if unqErr == nil && isJoinedVersionPath(val) {
									pos := fset.Position(lit.Pos())
									t.Errorf("%s:%d formats version string %q directly; use model.NormalizeBaseURL + model.EndpointURL", pos.Filename, pos.Line, val)
								}
							}
						}
						if sel.Sel.Name == "EndpointURL" && len(node.Args) >= 2 {
							if lit, ok := node.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								val, unqErr := strconv.Unquote(lit.Value)
								if unqErr == nil && isJoinedVersionPath(val) {
									pos := fset.Position(lit.Pos())
									t.Errorf("%s:%d passes version string %q to EndpointURL leaf", pos.Filename, pos.Line, val)
								}
							}
						}
					}
				}
				return true
			})
		}
	}
}

func isJoinedVersionPath(s string) bool {
	if strings.Contains(s, "://") {
		return false
	}
	if strings.Contains(s, "/v1/app/") {
		return false
	}
	lower := strings.ToLower(s)
	return lower == "/v1" ||
		lower == "/v1beta" ||
		strings.Contains(lower, "/v1/") ||
		strings.Contains(lower, "/v1beta/")
}
