package fs2server

import (
	"fmt"
	"testing"
)

// quest_chain_full_internal_test.go —— 全量主线可通性回归（P1 Task 7）。
//
// 324 个节点（16 个章回）连成一条链：链头唯一、prev/next 双向一致、
// 每环步骤可执行、链上节点全部能从链头走到。TestMainQuestChainPlayable
// 负责「真跑一遍接/交」，这里补结构完整性。

// 主线节点总数（客户端表去重后）。数字变了说明客户端表或生成器变了，
// 需要重新核对分片，而不是让测试悄悄放过。
const wantMainlineNodes = 324

func TestMainlineChainIntegrity(t *testing.T) {
	mustLoadRealQuestConfig(t)
	ids := MainlineQuestIDs()
	if len(ids) != wantMainlineNodes {
		t.Fatalf("主线节点数 %d != 期望 %d（分片未重新生成？）", len(ids), wantMainlineNodes)
	}
	head, tail := "", ""
	for _, id := range ids {
		q, _ := QuestByID(id)
		if q.Prev == "" {
			if head != "" {
				t.Fatalf("链头不唯一: %q 与 %q", head, id)
			}
			head = id
		}
		if q.Next == "" {
			tail = id
		}
		if q.Prev != "" {
			p, ok := QuestByID(q.Prev)
			if !ok {
				t.Fatalf("%s 的 prev=%q 不存在", id, q.Prev)
			}
			if p.Next != id {
				t.Fatalf("prev/next 不双向: %s.prev=%s 但 %s.next=%q", id, q.Prev, q.Prev, p.Next)
			}
		}
		if q.Next != "" {
			n, ok := QuestByID(q.Next)
			if !ok {
				t.Fatalf("%s 的 next=%q 不存在", id, q.Next)
			}
			if n.Prev != id {
				t.Fatalf("next/prev 不双向: %s.next=%s 但 %s.prev=%q", id, q.Next, q.Next, n.Prev)
			}
		}
		// 等级门槛随章回递增，不能出现 1 级就能接末章的情况。
		if q.LevelReq < 1 {
			t.Fatalf("%s 缺等级门槛", id)
		}
		if q.JingjieReq < 1 || q.JingjieReq > 5 {
			t.Fatalf("%s 境界门槛异常: %d", id, q.JingjieReq)
		}
	}
	if head == "" || tail == "" {
		t.Fatalf("链头/链尾缺失: head=%q tail=%q", head, tail)
	}
	// 从链头走一遍，必须正好覆盖全部节点。
	seen := map[string]bool{}
	cur := head
	for cur != "" {
		if seen[cur] {
			t.Fatalf("链条成环于 %q", cur)
		}
		seen[cur] = true
		q, _ := QuestByID(cur)
		cur = q.Next
	}
	if len(seen) != len(ids) {
		t.Fatalf("链上可达节点 %d != 配置节点 %d", len(seen), len(ids))
	}
}

func TestMainlineStepsAreExecutable(t *testing.T) {
	mustLoadRealQuestConfig(t)
	totalSteps := 0
	for _, id := range MainlineQuestIDs() {
		q, _ := QuestByID(id)
		if len(q.Steps) < 2 {
			t.Fatalf("%s 步骤数 %d，主线至少要「接取 + 交付」两步", id, len(q.Steps))
		}
		if q.Steps[0].Kind != "talk_npc" || q.Steps[len(q.Steps)-1].Kind != "talk_npc" {
			t.Fatalf("%s 首尾必须是 talk_npc: %+v", id, q.Steps)
		}
		if !q.ClientKnown {
			t.Fatalf("%s 缺 client_known，471 会把面板奖励清 0", id)
		}
		prevTravel := false
		for i, s := range q.Steps {
			if err := validateStep(s, prevTravel); err != nil {
				t.Fatalf("%s step[%d] 非法: %v", id, i, err)
			}
			prevTravel = s.Kind == "travel"
			totalSteps++
		}
	}
	if totalSteps < 600 {
		t.Fatalf("总步骤数 %d 偏少，生成器可能把中间步全丢了", totalSteps)
	}
}

func TestMainlineChaptersCoverAllSixteen(t *testing.T) {
	mustLoadRealQuestConfig(t)
	// 章回信息在客户端表里，服务端靠 category 透传；这里用 level_req 分档
	// 作为代理指标，确认 16 章回的等级曲线确实铺开了（1 级 → 50 级）。
	minLevel, maxLevel := int32(999), int32(0)
	buckets := map[int32]int{}
	for _, id := range MainlineQuestIDs() {
		q, _ := QuestByID(id)
		if q.LevelReq < minLevel {
			minLevel = q.LevelReq
		}
		if q.LevelReq > maxLevel {
			maxLevel = q.LevelReq
		}
		buckets[q.LevelReq]++
	}
	if minLevel != 1 {
		t.Fatalf("首环等级应为 1，实得 %d", minLevel)
	}
	if maxLevel != 50 {
		t.Fatalf("末环等级应为 50，实得 %d", maxLevel)
	}
	// 16 个章回 16 个等级档位（同档可能跨章回，允许少于 16 个不同值但不该只剩几个）。
	if len(buckets) < 12 {
		t.Fatalf("等级档位只有 %d 种，曲线没铺开: %s", len(buckets), fmt.Sprint(buckets))
	}
}


