package handlers

import (
	shajiepkg "fs2server/internal/shajie"
	"testing"

	"fs2server"
)

// TestDreamCopyFlowWiring 守住梦境朝歌的流程接线：任务链顺序、节点类型、编成挂载
// 与两个机制字段必须在数据里真实存在（配置漂移时这条会先红，而不是等到真机卡关）。
func TestDreamCopyFlowWiring(t *testing.T) {
	flow, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	cp := flow.Copy("梦境朝歌")
	if cp == nil {
		t.Fatal("梦境朝歌 没有阶段流程配置")
	}
	wantChain := []string{"sj_mjcgMa01", "sj_mjcgMa02", "sj_mjcgMa03", "sj_mjcgM001", "sj_mjcgM0025", "sj_mjcgM003"}
	if len(cp.Nodes) != len(wantChain) {
		t.Fatalf("节点数=%d want %d", len(cp.Nodes), len(wantChain))
	}
	for i, q := range wantChain {
		if cp.Nodes[i].Quest != q {
			t.Fatalf("第 %d 个节点任务=%q want %q", i+1, cp.Nodes[i].Quest, q)
		}
	}
	if cp.Nodes[0].Kind != fs2server.ShajieNodeReach {
		t.Fatalf("首节点应为 reach 引导，实得 %q", cp.Nodes[0].Kind)
	}
	for i := 1; i <= 4; i++ {
		if cp.Nodes[i].Kind != fs2server.ShajieNodeInteractAll {
			t.Fatalf("第 %d 个节点应为 interact_all（病魔/心结都走交互战），实得 %q", i+1, cp.Nodes[i].Kind)
		}
	}
	if cp.Nodes[5].Kind != fs2server.ShajieNodeBoss {
		t.Fatalf("终局妲己必须是 boss 节点（走 StartBossFight 结算），实得 %q", cp.Nodes[5].Kind)
	}
	if !cp.StrictOrder {
		t.Fatal("梦境朝歌 必须 strict_order：否则点妲己会把任务链直接补到 M003，跳过病魔与心结")
	}
	// 三处心结各挂一份编成（interact_all 只能在实体级指定不同编成）。
	if got := len(cp.Nodes[4].Entities); got != 3 {
		t.Fatalf("心结节点实体数=%d want 3", got)
	}
	for _, e := range cp.Nodes[4].Entities {
		if _, ok := flow.Fight("梦境朝歌", e.Enemy); !ok {
			t.Fatalf("心结实体 %q 的 enemy=%q 没有对应编成", e.Key, e.Enemy)
		}
	}

	// 病魔：吞噬配置必须存在，且目标名与编成里的单位名一致。
	bingmo, ok := flow.Fight("梦境朝歌", "sj_mjcgM001")
	if !ok {
		t.Fatal("病魔节点缺少编成 sj_mjcgM001")
	}
	hasDevour, twins := false, 0
	for _, u := range bingmo.Units {
		if u.Name == "病魔" && u.Devour != nil && u.Devour.EveryTurns > 0 {
			hasDevour = true
		}
		if u.Name == "邪恶双子" {
			twins++
		}
	}
	if !hasDevour {
		t.Fatal("病魔必须配 devour（每 N 回合吞一只双子）")
	}
	if twins != 2 {
		t.Fatalf("邪恶双子数量=%d want 2（每 3 回合吞一只，第 6 回合吞完）", twins)
	}
	if bingmo.WinMode != "boss" {
		t.Fatalf("病魔战 win_mode=%q want boss", bingmo.WinMode)
	}

	// 妲己：心防流失 + 伯邑考保护单位 + 两段阶段。
	daji, ok := flow.Fight("梦境朝歌", "sj_mjcgM003")
	if !ok {
		t.Fatal("妲己节点缺少编成 sj_mjcgM003")
	}
	drainOK, protectedOK := false, false
	for _, u := range daji.Units {
		if u.Name == "妲己化身" && u.ProtectDrain != nil {
			drainOK = u.ProtectDrain.Unit == "伯邑考" && len(u.ProtectDrain.ByDifficulty) > 0
		}
		if u.Name == "伯邑考" && u.Role == fs2server.ShajieUnitProtected {
			protectedOK = true
		}
	}
	if !drainOK {
		t.Fatal("妲己必须配 protect_drain 且锁定伯邑考、按难度分档")
	}
	if !protectedOK {
		t.Fatal("伯邑考必须是 protected 单位（打不死、归零判负）")
	}
	if len(daji.Phases) != 2 {
		t.Fatalf("妲己阶段数=%d want 2（60%% 增援心魔、30%% 换技能组）", len(daji.Phases))
	}
	for i, ph := range daji.Phases {
		for _, u := range ph.Spawn {
			if u.Order < 7 || u.Order > 36 {
				t.Fatalf("阶段 %d 的增援单位 %q order=%d 必须在 7..36", i+1, u.Name, u.Order)
			}
		}
	}
}

// TestBossNoDevourAchievement 31018「兵粮寸断」：病魔一次没吞过双子且已被击杀
// 才算达成；吞过、判负局都不算。
func TestBossNoDevourAchievement(t *testing.T) {
	a := shajiepkg.ShajieAchievement{
		Trigger: shajiepkg.ShajieAchieveBossNoDevour,
		Unit:    "病魔",
	}
	enemies := []fs2server.EnemyFightStat{
		{ID: 1, Name: "病魔", Dead: true},
		{ID: 2, Name: "邪恶双子", Dead: true},
	}
	if !fightAchievementMet(a, fs2server.FightResult{Win: true, DevourCount: 0, Enemies: enemies}) {
		t.Fatal("未吞噬且病魔已死应达成 31018")
	}
	if fightAchievementMet(a, fs2server.FightResult{Win: true, DevourCount: 1, Enemies: enemies}) {
		t.Fatal("吞过双子就不该达成")
	}
	if fightAchievementMet(a, fs2server.FightResult{Win: false, DevourCount: 0, Enemies: enemies}) {
		t.Fatal("判负局不该达成（人没救下来）")
	}
	alive := []fs2server.EnemyFightStat{{ID: 1, Name: "病魔", Dead: false}}
	if fightAchievementMet(a, fs2server.FightResult{Win: true, DevourCount: 0, Enemies: alive}) {
		t.Fatal("病魔没死不该达成")
	}
}
