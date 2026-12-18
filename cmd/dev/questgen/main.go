// Command questgen 生成主线任务分片（P1）。
//
// 用法：
//
//	go run ./cmd/questgen -stats                    # 看客户端表能抽出多少章回/节点
//	go run ./cmd/questgen -out embed/data/quests    # 生成分片
package main

import (
	"flag"
	"fmt"
	"os"

	"fs2server/internal/questgen"
)

func main() {
	tasksPath := flag.String("tasks", "../fs2_emu_dev/data/tasks.json", "客户端任务表路径")
	missionDir := flag.String("mission", "../_offline/exported/data/info/mission", "客户端任务脚本目录（info/mission/*.lua.dec，补全传记/挑战等文本）")
	npcsPath := flag.String("npcs", "embed/data/npcs.json", "服务端 NPC 表路径（供任务使者挂载）")
	basePath := flag.String("base", "embed/data/quest_config.json", "已手调的任务配置（保留其步骤/奖励）")
	stats := flag.Bool("stats", false, "只打印章回/节点统计")
	out := flag.String("out", "", "分片输出目录（为空则不写盘）")
	side := flag.Bool("side", false, "生成支线/日常分片 side.json（与主线一起写）")
	event := flag.Bool("event", false, "生成活动分片 event.json（与主线一起写）")
	flag.Parse()

	raw, err := os.ReadFile(*tasksPath)
	if err != nil {
		fail("读客户端任务表: %v", err)
	}
	tasks, err := questgen.ParseTasks(raw)
	if err != nil {
		fail("解析客户端任务表: %v", err)
	}
	if *missionDir != "" {
		lua, err := questgen.ParseLuaTaskDir(*missionDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "任务脚本不可用，跳过（只影响传记/挑战类文本）: %v\n", err)
		} else {
			added, filled := questgen.MergeLuaTasks(tasks, lua)
			fmt.Printf("mission=%d 条脚本任务（新增 %d，补全 %d）\n", len(lua), added, filled)
		}
	}

	nodes := questgen.ExtractNodes(tasks)
	if *stats || *out == "" {
		byChapter := map[string]int{}
		for _, n := range nodes {
			byChapter[n.Chapter]++
		}
		for _, ch := range questgen.Chapters(nodes) {
			fmt.Printf("%-30s %3d\n", ch, byChapter[ch])
		}
		sideNodes := questgen.ExtractSideNodes(tasks)
		fams := map[string]int{}
		for _, n := range sideNodes {
			fams[n.Family]++
		}
		fmt.Printf("chapters=%d nodes=%d\n", len(questgen.Chapters(nodes)), len(nodes))
		fmt.Printf("side_nodes=%d side_families=%d\n", len(sideNodes), len(fams))
		evNodes := questgen.ExtractEventNodes(tasks)
		evGroups := map[string]int{}
		for _, n := range evNodes {
			evGroups[n.EventKind+"/"+n.Group]++
		}
		fmt.Printf("event_nodes=%d event_groups=%d\n", len(evNodes), len(evGroups))
		return
	}

	npcRaw, err := os.ReadFile(*npcsPath)
	if err != nil {
		fail("读 NPC 表: %v", err)
	}
	pool, err := questgen.ParseNPCs(npcRaw)
	if err != nil {
		fail("解析 NPC 表: %v", err)
	}
	base := map[string]questgen.QuestOut{}
	if raw, err := os.ReadFile(*basePath); err == nil {
		base, err = questgen.ParseQuestConfig(raw)
		if err != nil {
			fail("解析基础任务配置: %v", err)
		}
		fmt.Printf("base=%d 条人工节点（步骤/奖励保留）\n", len(base))
	}
	fmt.Printf("chapters=%d nodes=%d npcs=%d\n", len(questgen.Chapters(nodes)), len(nodes), len(pool))
	shards := map[string][]byte{}
	for name, data := range mustEmit(nodes, pool, base) {
		shards[name] = data
	}
	if *side {
		sideShards, err := questgen.EmitSide(questgen.ExtractSideNodes(tasks), pool)
		if err != nil {
			fail("生成支线分片: %v", err)
		}
		for name, data := range sideShards {
			shards[name] = data
		}
	}
	if *event {
		eventShards, err := questgen.EmitEvent(questgen.ExtractEventNodes(tasks), pool)
		if err != nil {
			fail("生成活动分片: %v", err)
		}
		for name, data := range eventShards {
			shards[name] = data
		}
	}
	writeShards(*out, shards)
}

func fail(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
