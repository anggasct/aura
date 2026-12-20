package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
)

const (
	silentNilCheck   = "silentnil"
	telemetryPackage = "internal/platform/telemetry"
)

var silentNilExemptMethods = []string{
	"Close",
	"Stop",
	"Shutdown",
	"Unwrap",
	"MarshalJSON",
	"MarshalText",
	"Validate",
	"validate",
	"Normalize",
	"ApplyDefaults",
	"Reset",
}

func findSilentNil(packages []sourcePackage) []string {
	var violations []string
	for i := range packages {
		pkg := &packages[i]
		if !within(pkg.path, "internal") || isTestKit(pkg.name) || within(pkg.path, telemetryPackage) {
			continue
		}
		for _, file := range pkg.files {
			for _, decl := range file.Decls {
				method, ok := decl.(*ast.FuncDecl)
				if !ok || method.Body == nil || len(method.Body.List) == 0 {
					continue
				}
				recvName, typeName, ok := pointerReceiver(method)
				if !ok || slices.Contains(silentNilExemptMethods, method.Name.Name) {
					continue
				}
				ifStmt, ok := method.Body.List[0].(*ast.IfStmt)
				if !ok || ifStmt.Init != nil || ifStmt.Else != nil || !checksIdentNilInOrChain(ifStmt.Cond, recvName) {
					continue
				}
				switch {
				case returnsTrailingError(method) && silentNilErrorBody(ifStmt.Body, trailingErrorName(method)):
					violations = append(violations, fmt.Sprintf("silentnil: %s %s.%s silently returns nil error when receiver is nil", pkg.path, typeName, method.Name.Name))
				case method.Name.Name == "Behaviors" && returnsOnlyNil(ifStmt.Body):
					violations = append(violations, fmt.Sprintf("silentnil: %s %s.%s silently returns nil when receiver is nil", pkg.path, typeName, method.Name.Name))
				}
			}
		}
	}
	return uniqueSorted(violations)
}

func pointerReceiver(method *ast.FuncDecl) (recvName, typeName string, ok bool) {
	if method.Recv == nil || len(method.Recv.List) != 1 {
		return "", "", false
	}
	field := method.Recv.List[0]
	if len(field.Names) != 1 {
		return "", "", false
	}
	if _, isPtr := ast.Unparen(field.Type).(*ast.StarExpr); !isPtr {
		return "", "", false
	}
	name := field.Names[0].Name
	if name == "" || name == "_" {
		return "", "", false
	}
	return name, receiverName(field.Type), true
}

func returnsTrailingError(method *ast.FuncDecl) bool {
	if method.Type.Results == nil || len(method.Type.Results.List) == 0 {
		return false
	}
	last := method.Type.Results.List[len(method.Type.Results.List)-1]
	ident, ok := ast.Unparen(last.Type).(*ast.Ident)
	return ok && ident.Name == "error"
}

func trailingErrorName(method *ast.FuncDecl) string {
	if method.Type.Results == nil || len(method.Type.Results.List) == 0 {
		return ""
	}
	last := method.Type.Results.List[len(method.Type.Results.List)-1]
	if len(last.Names) == 0 {
		return ""
	}
	return last.Names[len(last.Names)-1].Name
}

func checksIdentNilInOrChain(expr ast.Expr, identName string) bool {
	bin, ok := ast.Unparen(expr).(*ast.BinaryExpr)
	if !ok {
		return false
	}
	if bin.Op == token.LOR {
		return checksIdentNilInOrChain(bin.X, identName) || checksIdentNilInOrChain(bin.Y, identName)
	}
	if bin.Op != token.EQL {
		return false
	}
	return (isIdent(bin.X, identName) && isIdent(bin.Y, "nil")) || (isIdent(bin.X, "nil") && isIdent(bin.Y, identName))
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && id.Name == name
}

func silentNilErrorBody(block *ast.BlockStmt, errResultName string) bool {
	if block == nil || len(block.List) == 0 {
		return false
	}
	if len(block.List) == 2 && isDoneChannelRecv(block.List[0]) {
		if ret, ok := block.List[1].(*ast.ReturnStmt); ok {
			if len(ret.Results) == 1 && (isIdent(ret.Results[0], "nil") || isCtxErrCall(ret.Results[0])) {
				return true
			}
		}
	}
	ret, ok := block.List[len(block.List)-1].(*ast.ReturnStmt)
	if !ok {
		return false
	}
	if len(ret.Results) == 0 {
		return !assignsIdent(block.List[:len(block.List)-1], errResultName)
	}
	return isIdent(ret.Results[len(ret.Results)-1], "nil")
}

func returnsOnlyNil(block *ast.BlockStmt) bool {
	if block == nil || len(block.List) != 1 {
		return false
	}
	ret, ok := block.List[0].(*ast.ReturnStmt)
	return ok && len(ret.Results) == 1 && isIdent(ret.Results[0], "nil")
}

func isDoneChannelRecv(stmt ast.Stmt) bool {
	exprStmt, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	unary, ok := ast.Unparen(exprStmt.X).(*ast.UnaryExpr)
	if !ok || unary.Op != token.ARROW {
		return false
	}
	call, ok := ast.Unparen(unary.X).(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Done"
}

func isCtxErrCall(expr ast.Expr) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Err"
}

func assignsIdent(stmts []ast.Stmt, name string) bool {
	if name == "" {
		return false
	}
	for _, stmt := range stmts {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok {
			continue
		}
		for _, lhs := range assign.Lhs {
			if isIdent(lhs, name) {
				return true
			}
		}
	}
	return false
}
