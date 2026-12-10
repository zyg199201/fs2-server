package main

import (
	"fmt"
	"fs2server"
)

func main() {
	st, err := fs2server.LoadPlayer("players", 100009)
	if err != nil { fmt.Println("加载失败:", err); return }
	st.Normalize()
	cages := 0
	for _, s := range st.BagStacks {
		if _, ok := fs2server.ShoulongItem(s.CType); ok { cages += int(s.Amount) }
	}
	fmt.Println("剩余兽笼:", cages)
	fmt.Println("灵兽总数:", len(st.Summons))
	// 检查是否有 rarity=10 的神兽（新开出的应为 0 只；历史 2 只除外）
	divine := 0
	for i := range st.Summons {
		s := &st.Summons[i]
		p := fs2server.SummonProp(s.TypeID)
		if p.Rarity == 10 { divine++; fmt.Printf("  神兽: typeid=%d %s\n", s.TypeID, p.Name) }
	}
	fmt.Println("神兽数量(含历史):", divine)
}
