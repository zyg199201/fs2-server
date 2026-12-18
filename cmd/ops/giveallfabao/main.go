// giveallfabao 给玩家发放全部法宝（info_fabao_config 中的全部条目，已拥有的跳过）。
// 用法：giveallfabao <players目录> <uid>
package main

import (
	"fmt"
	fabaocfg "fs2server/internal/fabao"
	"os"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: giveallfabao <players目录> <uid>")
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

	maxID := uint32(0)
	have := map[uint32]bool{}
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID > maxID {
			maxID = st.FabaoList[i].FabaoID
		}
		have[st.FabaoList[i].TypeID] = true
	}

	added := 0
	for _, cfg := range fabaocfg.FabaoConfigs() {
		if have[cfg.TypeID] {
			continue
		}
		maxID++
		f := fs2server.NewFabaoInstance(cfg.TypeID)
		f.FabaoID = maxID
		f.Pos = int32(len(st.FabaoList) + 1)
		f.Name = cfg.Name
		st.FabaoList = append(st.FabaoList, f)
		added++
	}
	if added == 0 {
		fmt.Printf("uid=%d 已拥有全部法宝，无需发放\n", uid)
		return
	}
	if err := fs2server.SavePlayer(dir, uid, st); err != nil {
		fmt.Println("保存失败:", err)
		return
	}
	fmt.Printf("uid=%d 发放法宝 %d 件，当前共 %d 件\n", uid, added, len(st.FabaoList))
}
