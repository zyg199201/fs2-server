// addyuanbao 给指定玩家增加元宝（GM 测试工具）。
// 用法：go run ./cmd/addyuanbao <players目录> <uid> <数量>
package main

import (
	"fmt"
	"os"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 4 {
		fmt.Println("用法: addyuanbao <players目录> <uid> <数量>")
		return
	}
	uid64, err := strconv.ParseUint(os.Args[2], 10, 32)
	if err != nil {
		fmt.Println("uid 非法:", err)
		return
	}
	n, err := strconv.ParseUint(os.Args[3], 10, 64)
	if err != nil {
		fmt.Println("数量非法:", err)
		return
	}
	uid := uint32(uid64)
	st, err := fs2server.LoadPlayer(os.Args[1], uid)
	if err != nil {
		fmt.Println("加载失败:", err)
		return
	}
	st.Yuanbao += n
	if err := fs2server.SavePlayer(os.Args[1], uid, st); err != nil {
		fmt.Println("保存失败:", err)
		return
	}
	fmt.Printf("uid=%d 元宝 +%d -> %d\n", uid, n, st.Yuanbao)
}
