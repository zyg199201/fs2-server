package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHandlerUnpackBoundary 静态审计 handlers 生产代码：
// 除统一解包模块 handlers/unpack.go 与统一 guard 模块 handlers/equip_guard.go 外，
// 不允许任何函数直接做 args[i] 下标访问或 len(args) 调用。
// 只分析 AST，注释里的说明性文字不计入。
func TestHandlerUnpackBoundary(t *testing.T) {
	allowed := map[string]bool{"unpack.go": true, "equip_guard.go": true}
	dir := filepath.Join("..", "handlers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 handlers 目录: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	var violations []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") || allowed[e.Name()] {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s: %v", path, err)
		}
		checked++
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.IndexExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "args" {
					pos := fset.Position(x.Pos())
					violations = append(violations, pos.String())
				}
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "len" && len(x.Args) == 1 {
					if arg, ok := x.Args[0].(*ast.Ident); ok && arg.Name == "args" {
						pos := fset.Position(x.Pos())
						violations = append(violations, pos.String())
					}
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("未扫描到任何 handlers 生产文件")
	}
	if len(violations) > 0 {
		t.Fatalf("handlers 生产代码存在未收口到 unpack.go 的裸 args 访问（%d 处）:\n%s", len(violations), strings.Join(violations, "\n"))
	}
	t.Logf("已审计 %d 个 handlers 生产文件，统一解包边界通过", checked)
}
