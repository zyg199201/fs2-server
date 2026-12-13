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

	"fs2server/questgen"
)

func main() {
	tasksPath := flag.String("tasks", "../fs2_emu_dev/data/tasks.json", "客户端任务表路径")
	npcsPath := flag.String("npcs", "embed/data/npcs.json", "服务端 NPC 表路径（供任务使者挂载）")
	basePath := flag.String("base", "embed/data/quest_config.json", "已手调的任务配置（保留其步骤/奖励）")
	stats := flag.Bool("stats", false, "只打印章回/节点统计")
	out := flag.String("out", "", "分片输出目录（为空则不写盘）")
	flag.Parse()

	raw, err := os.ReadFile(*tasksPath)
	if err != nil {
		fail("读客户端任务表: %v", err)
	}
	tasks, err := questgen.ParseTasks(raw)
	if err != nil {
		fail("解析客户端任务表: %v", err)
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
		fmt.Printf("chapters=%d nodes=%d\n", len(questgen.Chapters(nodes)), len(nodes))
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
	emitTo(*out, nodes, pool, base)
}

func fail(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
