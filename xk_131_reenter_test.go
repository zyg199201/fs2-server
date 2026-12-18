package fs2server

// xk_131_reenter_test.go —— 战斗结束回城的场景重建守卫。
//
// 2026-12-03 用户真机报告：每场战斗结束后看不到角色、也无法移动。
// 根因：FinishFight 回城只发 28 enter_scene + NPC，缺登录口径的
// 284 hero_prop → 290 player_detail → 17 add_player → 284 rebind，
// 客户端切了场景却没有自己的 role 实体。
// 本测试锁住 sceneReenterPackets 的包序列与分帧（600ms 前/后），
// 防止再被简化成"只发 28"。

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

func TestReenterScenePacketOrder(t *testing.T) {
	st := &PlayerState{
		UID: 100005, Name: "九黎", Icon: 101, Level: 30, SceneState: SceneState{SceneID: 1002, PosX: 78, PosY: 104}, Faction: "九黎",
	}
	first, second := sceneReenterPackets(st)
	// 28 enter_scene → 284 hero_prop → 290 player_detail
	// [600ms] → 17 add_player → 284 hero_prop(rebind) → 82 player_info
	wantFirst := []uint32{28, 284, 290}
	wantSecond := []uint32{17, 284, 82}
	for i, w := range wantFirst {
		if i >= len(first) {
			t.Fatalf("前置包缺失：第 %d 个应为 pid %d", i+1, w)
		}
		if got := payloadPID(first[i]); got != w {
			t.Fatalf("前置包第 %d 个 pid=%d，期望 %d", i+1, got, w)
		}
	}
	for i, w := range wantSecond {
		if i >= len(second) {
			t.Fatalf("后置包缺失：第 %d 个应为 pid %d", i+1, w)
		}
		if got := payloadPID(second[i]); got != w {
			t.Fatalf("后置包第 %d 个 pid=%d，期望 %d（缺 17 会导致角色不可见、无法移动）", i+1, got, w)
		}
	}
}

// TestSummonResidLookup 灵兽 resid 补档守卫：Python 基线发 info_summon_prop
// 的 resid（11011→22001），缺它客户端头像白块。
func TestSummonResidLookup(t *testing.T) {
	if got := summonpkg.SummonResid(11011); got != 22001 {
		t.Fatalf("summonpkg.SummonResid(11011)=%d，期望 22001（刺灵形象资源）", got)
	}
	s := NewSummonInstance(1, 11011)
	if s.Resid != 22001 {
		t.Fatalf("NewSummonInstance 未写入 resid，实得 %d", s.Resid)
	}
	st := &PlayerState{UID: 1, SummonState: SummonState{Summons: []SummonInstance{{SummonID: 1, TypeID: 11011}}}}
	st.Normalize()
	if st.Summons[0].Resid != 22001 {
		t.Fatalf("Normalize 未补老档 resid，实得 %d", st.Summons[0].Resid)
	}
}

// TestSummonIDRemap 宠物实例 id 迁移：老档 summid=1 与客户端保留实体冲突，
// 点击宠物头像不会发出 429（面板打不开）。Normalize 迁移为 uid*100+k+1。
func TestSummonIDRemap(t *testing.T) {
	st := &PlayerState{
		UID: 100005, Name: "九黎",
		SummonState: SummonState{
			Summons:       []SummonInstance{{SummonID: 1, TypeID: 11011, Pos: 1}},
			FightSummonID: 1,
		},
	}
	st.Normalize()
	if st.Summons[0].SummonID != 10000501 {
		t.Fatalf("summid 应迁移为 10000501，实得 %d", st.Summons[0].SummonID)
	}
	if st.FightSummonID != 10000501 {
		t.Fatalf("出战 id 应同步为 10000501，实得 %d", st.FightSummonID)
	}
	// 二次归一化必须幂等（已迁移过的不能再次变大）
	st.Normalize()
	if st.Summons[0].SummonID != 10000501 {
		t.Fatalf("Normalize 非幂等，二次后 summid=%d", st.Summons[0].SummonID)
	}
}
