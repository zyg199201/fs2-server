// sethomegrade 把玩家家园等级设为指定值（默认最高级），并补满灵气/清空升级经验。
// 用法：go run ./cmd/sethomegrade <players目录> <uid> [等级]
package main

import (
	"fmt"
	"os"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: sethomegrade <players目录> <uid> [等级]")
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
	st.NormalizeHome()
	grade := fs2server.HomeGradeMax()
	if len(os.Args) > 3 {
		n, err := strconv.ParseInt(os.Args[3], 10, 32)
		if err != nil || n < 1 {
			fmt.Println("等级非法:", os.Args[3])
			return
		}
		grade = int32(n)
	}
	st.Home.Grade = grade
	st.Home.Exp = 0
	st.Home.Lingqi = st.Home.LingqiMax
	// GM 工具同时把妖仆补满，避免家园升满后仍因空闲妖仆不足而无法建造。
	if cap := st.HomeEffectiveServantCap(); cap > st.Home.Servants {
		st.Home.Servants = cap
	}
	if err := fs2server.SavePlayer(dir, uid, st); err != nil {
		fmt.Println("保存失败:", err)
		return
	}
	fmt.Printf("已设置 uid=%d 家园等级=%d（最高=%d）exp=%d 灵气=%d/%d 妖仆=%d/%d\n",
		uid, st.Home.Grade, fs2server.HomeGradeMax(), st.Home.Exp,
		st.Home.Lingqi, st.Home.LingqiMax, st.Home.Servants, st.Home.ServantCap)
}
