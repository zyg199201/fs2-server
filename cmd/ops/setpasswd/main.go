// setpasswd 把账号表里所有已注册账号的密码统一改成指定值。
//
// 用法：
//
//	go run ./cmd/setpasswd <accounts目录> <新密码>
package main

import (
	"fmt"
	"fs2server/internal/config"
	"log"
	"os"
	"sort"

	"fs2server"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "用法: setpasswd <accounts目录> <新密码>")
		os.Exit(2)
	}
	dir, pwd := os.Args[1], os.Args[2]
	if pwd == "" {
		fmt.Fprintln(os.Stderr, "新密码不能为空")
		os.Exit(2)
	}

	srv := fs2server.NewServer(&config.ServerConfig{AccountsDir: dir})
	if err := srv.LoadAccounts(); err != nil {
		log.Fatalf("读取账号表失败: %v", err)
	}
	names := make([]string, 0, len(srv.Accounts))
	for name, acc := range srv.Accounts {
		if acc == nil {
			continue
		}
		acc.Password = pwd
		names = append(names, name)
	}
	sort.Strings(names)
	if err := fs2server.SaveAccounts(dir, srv.Accounts); err != nil {
		log.Fatalf("写入账号表失败: %v", err)
	}
	fmt.Printf("已修改 %d 个账号的密码: %v\n", len(names), names)
}
