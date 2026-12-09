package main

// petlvl 一次性运维工具：把某个玩家的灵兽等级/境界直接写进存档，并按配置表
// 重算属性与技能（用于测试"50 级全技能"场景）。必须在服务端停止时执行，
// 否则运行中的 actor 会在退出时用内存状态覆盖本次修改。
//
// 用法：go run ./cmd/petlvl -uid 100005 -grade 50 -jingjie 3 -dir players

import (
	"flag"
	"fmt"
	"log"

	"fs2server"
)

func main() {
	uid := flag.Uint("uid", 100005, "玩家 uid")
	grade := flag.Uint("grade", 50, "灵兽等级")
	jingjie := flag.Uint("jingjie", 3, "灵兽境界")
	dir := flag.String("dir", "players", "存档目录（相对服务端工作目录）")
	flag.Parse()

	st, err := fs2server.LoadPlayer(*dir, uint32(*uid))
	if err != nil {
		log.Fatalf("读存档失败: %v", err)
	}
	if len(st.Summons) == 0 {
		log.Fatalf("uid=%d 没有灵兽实例", *uid)
	}
	for i := range st.Summons {
		s := &st.Summons[i]
		s.Grade = uint32(*grade)
		s.Jingjie = uint32(*jingjie)
		fs2server.ApplySummonGrowth(s)
		fmt.Printf("灵兽 %s typeid=%d grade=%d jingjie=%d hp=%d att=%d def=%d spe=%d skills=%v lib=%d\n",
			s.Name, s.TypeID, s.Grade, s.Jingjie, s.MaxHP, s.Att, s.Def, s.Spe, s.Skills, len(s.SkillLib))
	}
	if err := fs2server.SavePlayer(*dir, uint32(*uid), st); err != nil {
		log.Fatalf("写存档失败: %v", err)
	}
	fmt.Println("已写回存档")
}
