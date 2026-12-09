// resethome 把指定玩家的家园数据重置为初始状态（GM 工具）。
// 用法：go run ./cmd/resethome <players目录> <uid>
package main

import (
	"fmt"
	"os"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: resethome <players目录> <uid>")
		return
	}
	uid64, err := strconv.ParseUint(os.Args[2], 10, 32)
	if err != nil {
		fmt.Println("uid 非法:", err)
		return
	}
	uid := uint32(uid64)
	dir := os.Args[1]
	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		fmt.Println("加载失败:", err)
		return
	}
	st.Home = fs2server.HomeData{}
	st.NormalizeHome()
	if err := fs2server.SavePlayer(dir, uid, st); err != nil {
		fmt.Println("保存失败:", err)
		return
	}
	fmt.Printf("已重置 uid=%d 家园：grade=%d exp=%d lingqi=%d/%d servants=%d/%d buildings=%d tasks=%d learned=%d\n",
		uid, st.Home.Grade, st.Home.Exp, st.Home.Lingqi, st.Home.LingqiMax,
		st.Home.Servants, st.Home.ServantCap, len(st.Home.Buildings), len(st.Home.Tasks), len(st.Home.Learned))
}
