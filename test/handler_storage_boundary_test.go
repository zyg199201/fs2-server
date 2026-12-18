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

// TestHandlerStorageBoundary P4 第十六/十七批存储边界静态审计：
// handlers 生产代码只能调用根包存储层 API，不得直接 import os/io/filepath
// 做文件读写，也不得直接调用 fs2server.LoadPlayer/SavePlayer/ScanPlayers。
func TestHandlerStorageBoundary(t *testing.T) {
	forbiddenImports := map[string]bool{
		"os": true, "io": true, "io/ioutil": true,
		"bufio": true, "path/filepath": true,
	}
	forbiddenSelectors := map[string]bool{
		"fs2server.LoadPlayer":   true,
		"fs2server.SavePlayer":   true,
		"fs2server.ScanPlayers":  true,
		"fs2server.LoadAccounts": true,
		"fs2server.SaveAccounts": true,
	}
	fset := token.NewFileSet()
	dir := filepath.Join("..", "handlers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 handlers 目录失败: %v", err)
	}
	audited := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		audited++
		path := filepath.Join(dir, ent.Name())
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", path, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if forbiddenImports[p] || strings.HasPrefix(p, "os/") {
				t.Errorf("%s 禁止直接导入 %q：磁盘/IO 访问应放到根包存储层", ent.Name(), p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if ident.Name == "os" {
				t.Errorf("%s 禁止直接调用 os.%s", ent.Name(), sel.Sel.Name)
			}
			full := ident.Name + "." + sel.Sel.Name
			if forbiddenSelectors[full] {
				t.Errorf("%s 禁止直接调用 %s：应改用根包存储层接口", ent.Name(), full)
			}
			return true
		})
	}
	if audited < 60 {
		t.Fatalf("审计文件数异常：%d", audited)
	}
	t.Logf("已审计 %d 个 handlers 生产文件，存储边界通过", audited)
}
