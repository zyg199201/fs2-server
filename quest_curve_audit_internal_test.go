package fs2server

import (
	"fmt"
	"sort"
	"testing"
)

// quest_curve_audit_internal_test.go —— 序章→主线的等级曲线审计（P3，2026-12-13）。
//
// 目的：确认玩家顺着主线做下去，每个节点接取时「自然等级」都不低于 level_req，
// 即不会出现「任务还没解锁、又没有别的升级途径」的断档。
//
// 口径：
//   - 自然等级只按**主线自身奖励**累计（不含斩妖/日常/支线），是最保守的下界；
//   - 升级需求用 ExpNextForLevel（100 + level²×100）；
//   - 缺口 = 节点 level_req 所需总经验 − 到此为止累计的主线经验。

// expForLevelRange 返回从 from 级升到 to 级需要的累计经验。
func expForLevelRange(from, to uint32) uint64 {
	var sum uint64
	for l := from; l < to; l++ {
		sum += uint64(ExpNextForLevel(l))
	}
	return sum
}

// mainlineNodesInOrder 按链序返回主线节点（链头→链尾，跨分片）。
func mainlineNodesInOrder() []*QuestConfig {
	ids := MainlineQuestIDs()
	out := make([]*QuestConfig, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		q, ok := QuestByID(id)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, q)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// TestMainlineExpCurveAudit 打印每个章回开头时的「主线自然等级 vs 门槛」，
// 任何一级缺口都算断档（主线自身必须能顺次解锁下一章，不依赖日常兜底）。
func TestMainlineExpCurveAudit(t *testing.T) {
	mustLoadRealQuestConfig(t)
	qs := mainlineNodesInOrder()
	if len(qs) == 0 {
		t.Fatal("主线没有节点")
	}

	// 按链序走：先按 prev/next 串成一条，而不是按 id 字典序（跨分片后 id 序不可靠）。
	head := ""
	nextOf := map[string]string{}
	for _, q := range qs {
		if q.Prev != "" {
			nextOf[q.Prev] = q.ID
		}
	}
	for _, q := range qs {
		if q.Prev == "" {
			head = q.ID
			break
		}
	}
	ordered := make([]*QuestConfig, 0, len(qs))
	for id := head; id != ""; id = nextOf[id] {
		q, ok := QuestByID(id)
		if !ok {
			break
		}
		ordered = append(ordered, q)
	}
	if len(ordered) != len(qs) {
		t.Fatalf("链序走了 %d 个，配置里有 %d 个（说明有节点不在主链上）", len(ordered), len(qs))
	}

	var totalExp uint64
	lastLv := int32(-1)
	var chapterExp uint64
	var chapterNodes int
	var worstGapLv int32
	var worstGapExp uint64
	for i, q := range ordered {
		if q.LevelReq != lastLv {
			if lastLv >= 0 {
				fmt.Printf("门槛 %2d 起的段落：节点=%2d 经验=%8d 末节点自然等级=%2d\n",
					lastLv, chapterNodes, chapterExp, naturalLevel(totalExp))
			}
			lastLv = q.LevelReq
			chapterExp, chapterNodes = 0, 0
			lv, inLevel := levelAndProgress(totalExp)
			if lv < q.LevelReq {
				gap := expForLevelRange(uint32(lv), uint32(q.LevelReq)) - inLevel
				fmt.Printf("  !! 断档：门槛 %d 段开头（%s），自然等级=%d，差 %d 经验\n",
					q.LevelReq, q.ID, lv, gap)
				if int32(q.LevelReq)-lv > worstGapLv {
					worstGapLv = int32(q.LevelReq) - lv
					worstGapExp = gap
				}
			}
			_ = i
		}
		chapterNodes++
		chapterExp += uint64(q.Reward.Exp)
		totalExp += uint64(q.Reward.Exp)
	}
	fmt.Printf("门槛 %2d 起的段落：节点=%2d 经验=%8d\n", lastLv, chapterNodes, chapterExp)
	fmt.Printf("主线合计：节点=%d 经验=%d 最终自然等级=%d\n", len(ordered), totalExp, naturalLevel(totalExp))
	if worstGapLv >= 1 {
		t.Fatalf("存在 %d 级断档（缺 %d 经验），主线自身撑不到下一章", worstGapLv, worstGapExp)
	}
}

// naturalLevel 按累计经验算出自然等级（不超过 MaxLevel）。
func naturalLevel(totalExp uint64) int32 {
	lv, _ := levelAndProgress(totalExp)
	return lv
}

// levelAndProgress 返回（等级, 当前等级内已积累的经验）。
func levelAndProgress(totalExp uint64) (int32, uint64) {
	var lv uint32 = 1
	need := uint64(ExpNextForLevel(lv))
	for totalExp >= need && lv < MaxLevel {
		totalExp -= need
		lv++
		need = uint64(ExpNextForLevel(lv))
	}
	return int32(lv), totalExp
}
