package config

import (
	"fmt"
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
			for _, violation := range findVersionPathViolations(fset, file) {
				t.Error(violation)
			}
		}
	}
}

func TestVersionStringASTScannerCatchesUnqualifiedEndpointURL(t *testing.T) {
	t.Parallel()

	badSrc := `package model

import "fmt"

func bad(base, id string) []string {
	return []string{
		EndpointURL(base, "/v1/chat/completions"),
		EndpointURL(base, "/v1beta/models/"+id),
		model.EndpointURL(base, "/v1/responses"),
		base + "/v1/messages",
		fmt.Sprintf("%s/v1beta/models/%s", base, id),
	}
}
`
	fset := token.NewFileSet()
	badFile, err := parser.ParseFile(fset, "synthetic_bad.go", badSrc, 0)
	if err != nil {
		t.Fatalf("ParseFile(bad): %v", err)
	}
	violations := findVersionPathViolations(fset, badFile)
	if len(violations) < 5 {
		t.Fatalf("got %d violations %v, want at least 5 (including unqualified EndpointURL)", len(violations), violations)
	}

	goodSrc := `package model

func good(base, id string) []string {
	return []string{
		EndpointURL(base, "/chat/completions"),
		EndpointURL(base, "/models/"+id+":generateContent"),
	}
}
`
	goodFile, err := parser.ParseFile(fset, "synthetic_good.go", goodSrc, 0)
	if err != nil {
		t.Fatalf("ParseFile(good): %v", err)
	}
	if got := findVersionPathViolations(fset, goodFile); len(got) != 0 {
		t.Fatalf("unexpected violations on clean snippet: %v", got)
	}
}

func calleeName(expr ast.Expr) string {
	switch fn := expr.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	default:
		return ""
	}
}

func findVersionPathViolations(fset *token.FileSet, file *ast.File) []string {
	var violations []string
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
						violations = append(violations, fmt.Sprintf("%s:%d joins version string %q directly; use model.NormalizeBaseURL + model.EndpointURL", pos.Filename, pos.Line, val))
					}
				}
			}
		case *ast.CallExpr:
			name := calleeName(node.Fun)
			if name == "Sprintf" && len(node.Args) > 0 {
				if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					val, unqErr := strconv.Unquote(lit.Value)
					if unqErr == nil && isJoinedVersionPath(val) {
						pos := fset.Position(lit.Pos())
						violations = append(violations, fmt.Sprintf("%s:%d formats version string %q directly; use model.NormalizeBaseURL + model.EndpointURL", pos.Filename, pos.Line, val))
					}
				}
			}
			if name == "EndpointURL" && len(node.Args) >= 2 {
				if lit, ok := node.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					val, unqErr := strconv.Unquote(lit.Value)
					if unqErr == nil && isJoinedVersionPath(val) {
						pos := fset.Position(lit.Pos())
						violations = append(violations, fmt.Sprintf("%s:%d passes version string %q to EndpointURL leaf", pos.Filename, pos.Line, val))
					}
				}
			}
		}
		return true
	})
	return violations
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
