package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateArchBanDirectSQLiteMigrateOutsideStorageUpgrade(t *testing.T) {
	t.Parallel()
	repoRoot := filepath.Join("..", "..")
	allowlisted := map[string]bool{
		"internal/platform/storage/upgrade.go":      true,
		"internal/channels/matrix/store.go":         true,
		"internal/modules/eval/benchmark/runner.go": true,
		"internal/modules/eval/persona/persona.go":  true,
		"internal/platform/sqlite/compat.go":        true,
		"internal/platform/sqlite/migrate.go":       true,
	}

	var violations []string
	fset := token.NewFileSet()
	for _, rootDir := range []string{"internal", "cmd"} {
		absRoot := filepath.Join(repoRoot, rootDir)
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "sqlitetest" || d.Name() == "testdata" {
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
			if allowlisted[relSlash] {
				return nil
			}
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			sqliteAliases := map[string]bool{}
			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if impPath == "github.com/anggasct/aura/internal/platform/sqlite" {
					alias := "sqlite"
					if imp.Name != nil && imp.Name.Name != "" {
						alias = imp.Name.Name
					}
					sqliteAliases[alias] = true
				}
			}
			if len(sqliteAliases) == 0 {
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				ident, ok := sel.X.(*ast.Ident)
				if !ok || !sqliteAliases[ident.Name] {
					return true
				}
				if sel.Sel.Name == "Migrate" || sel.Sel.Name == "OpenAndMigrate" {
					pos := fset.Position(call.Pos())
					violations = append(violations, relSlash+":"+strconvItoa(pos.Line)+": direct "+ident.Name+"."+sel.Sel.Name+" call forbidden; use storage.OpenAndMigrateWithBackup")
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
		t.Fatalf("direct sqlite.Migrate/OpenAndMigrate violations:\n%s", strings.Join(violations, "\n"))
	}
}

func strconvItoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
