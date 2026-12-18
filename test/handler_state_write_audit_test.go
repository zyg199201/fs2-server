package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// legacyStateWriteFiles 是 P4 第二十九批登记的直接写 PlayerState 存量文件白名单。
// 新改动不得向该名单新增文件；每迁移一个域即从名单移除并同步收紧断言。
var legacyStateWriteFiles = map[string]bool{}

func isPlayerStateExpr(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "st"
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == "a" && x.Sel.Name == "State" {
			return true
		}
	case *ast.IndexExpr:
		return isPlayerStateExpr(x.X)
	case *ast.StarExpr:
		return isPlayerStateExpr(x.X)
	case *ast.ParenExpr:
		return isPlayerStateExpr(x.X)
	}
	return false
}

// TestHandlerStateWriteBoundary P4 第二十九批 handler 状态写入静态审计：
// handler 层生产文件不得直接给 st.* / a.State.* 赋值或 append，须调用根包状态层 API。
// 已登记存量文件在 legacyStateWriteFiles 中，迁移完成即移除。
func TestHandlerStateWriteBoundary(t *testing.T) {
	dir := filepath.Join("..", "handlers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 handlers 目录失败: %v", err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	var violations []string
	audited := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		name := ent.Name()
		audited++
		path := filepath.Join(dir, name)
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", path, err)
		}
		var local []string
		record := func(pos token.Pos, what string) {
			p := fset.Position(pos)
			local = append(local, p.String()+": "+what)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range x.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && isPlayerStateExpr(sel.X) {
						record(lhs.Pos(), "直接写状态字段 "+sel.Sel.Name)
					}
					if idx, ok := lhs.(*ast.IndexExpr); ok && isPlayerStateExpr(idx.X) {
						record(lhs.Pos(), "直接写状态索引字段")
					}
				}
			case *ast.IncDecStmt:
				if sel, ok := x.X.(*ast.SelectorExpr); ok && isPlayerStateExpr(sel.X) {
					record(x.Pos(), "直接自增/自减状态字段 "+sel.Sel.Name)
				}
				if idx, ok := x.X.(*ast.IndexExpr); ok && isPlayerStateExpr(idx.X) {
					record(x.Pos(), "直接自增/自减状态索引字段")
				}
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "append" && len(x.Args) >= 1 {
					if sel, ok := x.Args[0].(*ast.SelectorExpr); ok && isPlayerStateExpr(sel.X) {
						record(x.Pos(), "直接 append 状态字段 "+sel.Sel.Name)
					}
				}
			}
			return true
		})
		if len(local) == 0 {
			continue
		}
		seen[name] = true
		if !legacyStateWriteFiles[name] {
			for _, v := range local {
				violations = append(violations, v)
			}
		}
	}
	for name := range legacyStateWriteFiles {
		if !seen[name] {
			t.Errorf("白名单文件 %s 已无直接状态写入，请从 legacyStateWriteFiles 移除", name)
		}
	}
	sort.Strings(violations)
	if len(violations) > 0 {
		t.Fatalf("handlers 生产代码存在未收口到状态层的直接写入（%d 处）:\n%s", len(violations), strings.Join(violations, "\n"))
	}
	if audited < 60 {
		t.Fatalf("审计文件数异常：%d", audited)
	}
	t.Logf("已审计 %d 个 handlers 生产文件，%d 个存量白名单文件待迁移", audited, len(legacyStateWriteFiles))
}
