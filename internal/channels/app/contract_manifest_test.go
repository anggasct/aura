package appchannel

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestContractManifestCoversEveryServeHTTPRouteAndErrorCode(t *testing.T) {
	t.Parallel()
	endpoints := ContractRESTEndpoints()
	if len(endpoints) == 0 {
		t.Fatal("ContractRESTEndpoints returned empty slice")
	}

	seenEndpoints := map[string]struct{}{}
	paths := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		key := ep.Method + " " + ep.Path
		if _, dup := seenEndpoints[key]; dup {
			t.Errorf("duplicate REST endpoint in manifest: %s", key)
		}
		seenEndpoints[key] = struct{}{}
		paths = append(paths, ep.Path)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "handler.go", nil, 0)
	if err != nil {
		t.Fatalf("parse handler.go: %v", err)
	}
	var routeLiterals []string
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if ok && fn.Name.Name != "ServeHTTP" {
			return false
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		val, unqErr := strconv.Unquote(lit.Value)
		if unqErr != nil {
			return true
		}
		if strings.HasPrefix(val, "/v1/app/") || strings.HasPrefix(val, "/v1/telephony/") {
			routeLiterals = append(routeLiterals, val)
		}
		return true
	})
	if len(routeLiterals) == 0 {
		t.Fatal("failed to extract route literals from ServeHTTP")
	}

	for _, lit := range routeLiterals {
		matched := false
		for _, epPath := range paths {
			if strings.HasSuffix(lit, "/") {
				if strings.HasPrefix(epPath, lit) {
					matched = true
					break
				}
			} else if epPath == lit {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("ServeHTTP route literal %q is missing from ContractRESTEndpoints()", lit)
		}
	}

	codes := ContractErrorCodes()
	for _, errFile := range []string{"errors.go", filepath.Join("..", "..", "platform", "configcontrol", "errors.go")} {
		parsed, parseErr := parser.ParseFile(fset, errFile, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", errFile, parseErr)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "ErrorCode") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, unqErr := strconv.Unquote(lit.Value)
				if unqErr != nil {
					continue
				}
				if !slices.Contains(codes, val) {
					t.Errorf("error code %s (%q) in %s missing from ContractErrorCodes()", name.Name, val, errFile)
				}
			}
			return true
		})
	}
}
