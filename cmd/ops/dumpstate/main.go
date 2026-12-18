// 临时排查工具：读取玩家存档并打印装备收集/实例概况。
// 运行：go run ./cmd/dumpstate <players 目录> <uid>
package main

import (
	"fmt"
	equipcfg "fs2server/internal/equip"
	"os"
	"sort"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: dumpstate <players目录> <uid>")
		return
	}
	uid64, _ := strconv.ParseUint(os.Args[2], 10, 32)
	st, err := fs2server.LoadPlayer(os.Args[1], uint32(uid64))
	if err != nil {
		fmt.Println("加载失败:", err)
		return
	}
	st.Normalize()
	fmt.Printf("元宝=%d 铜钱=%d\n", st.Yuanbao, st.Cash)
	fmt.Printf("家园: grade=%d exp=%d lingqi=%d/%d servants=%d/%d\n",
		st.Home.Grade, st.Home.Exp, st.Home.Lingqi, st.Home.LingqiMax, st.Home.Servants, st.Home.ServantCap)
	for _, b := range st.Home.Buildings {
		fmt.Printf("  建筑 id=%d type=%s zone=%d state=%d pos=(%d,%d) dir=%d\n",
			b.ID, b.Type, b.ZoneID, b.State, b.X, b.Y, b.Dir)
	}
	for _, t := range st.Home.Tasks {
		fmt.Printf("  任务 kind=%s bid=%d research=%s finish=%d ripe=%v\n",
			t.Kind, t.BuildingID, t.Research, t.FinishAt, t.Ripe)
	}
	fmt.Println("按门派收集:")
	for setID, byDept := range st.EquipCollectedByDept {
		for dept, slots := range byDept {
			places := make([]int32, 0, len(slots))
			for p, ok := range slots {
				if ok {
					places = append(places, p)
				}
			}
			sort.Slice(places, func(i, j int) bool { return places[i] < places[j] })
			fmt.Printf("  set=%d dept=%s 部位=%v\n", setID, dept, places)
		}
	}
	fmt.Println("按等级档收集:")
	levelKeys := make([]int32, 0, len(st.EquipCollectedByLevel))
	for k := range st.EquipCollectedByLevel {
		levelKeys = append(levelKeys, k)
	}
	sort.Slice(levelKeys, func(i, j int) bool { return levelKeys[i] < levelKeys[j] })
	for _, key := range levelKeys {
		setID := key / 100
		lidx := key % 100
		lv := int32(0)
		if 0 < lidx && int(lidx) <= len(equipcfg.CollectLevels) {
			lv = equipcfg.CollectLevels[lidx-1]
		}
		fmt.Printf("  set=%d 等级档=%d(lv%d)\n", setID, lidx, lv)
		byDept := st.EquipCollectedByLevel[key]
		depts := make([]string, 0, len(byDept))
		for dept := range byDept {
			depts = append(depts, dept)
		}
		sort.Strings(depts)
		for _, dept := range depts {
			places := make([]int32, 0, len(byDept[dept]))
			for p, ok := range byDept[dept] {
				if ok {
					places = append(places, p)
				}
			}
			sort.Slice(places, func(i, j int) bool { return places[i] < places[j] })
			fmt.Printf("    dept=%s 部位=%v\n", dept, places)
		}
	}
	fmt.Println("收集套装数:", len(st.EquipCollected))
	for setID, slots := range st.EquipCollected {
		places := make([]int32, 0, len(slots))
		for p, ok := range slots {
			if ok {
				places = append(places, p)
			}
		}
		sort.Slice(places, func(i, j int) bool { return places[i] < places[j] })
		fmt.Printf("  set=%d 部位=%v 配置件数=%d\n", setID, places, len(equipcfg.EquipKeysBySet(setID)))
	}
	fmt.Println("装备实例数:", len(st.EquipInstances))
	ids := make([]uint32, 0, len(st.EquipInstances))
	for id := range st.EquipInstances {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		inst := st.EquipInstances[id]
		cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
		if !ok {
			fmt.Printf("  id=%d type=%s 配置缺失 bag=%d pos=%d\n", id, inst.Type, inst.Bag, inst.Pos)
			continue
		}
		worn := ""
		if inst.Bag == 0 && inst.Pos == 0 {
			worn = " (穿戴中)"
		}
		fmt.Printf("  id=%d type=%s set=%d 部位=%d 派系=%s bag=%d pos=%d%s\n",
			id, inst.Type, cfg.SetID, cfg.PlaceIndex, cfg.Department, inst.Bag, inst.Pos, worn)
	}
}
