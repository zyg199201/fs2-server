package handlers

import (
	summonpkg "fs2server/internal/summon"
	"testing"

	"fs2server"
)

// TestOpenShoulongUsesRaceAndQuality 验证兽笼开宠按新规则：
// 魔族兽笼只开魔族灵兽、品质按描述/S 后缀（LS03054S 是 S=稀有）、
// 技能随机激活且不超过 5 个。
func TestOpenShoulongUsesRaceAndQuality(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons = nil
	f.st.FightSummonID = 0
	// 用户口径 2026-12-13：开笼要求「玩家境界 ≥ 携带境界」，灵虚笼必须灵虚角色才能开。
	f.st.Level = 100
	f.st.JIngjie = fs2server.JingjieByLevel(f.st.Level)
	// LS03054S：grow=3（成长档）· 灵虚 · 魔族 · S 后缀（稀有品质）。
	f.st.Items["LS03054S"] = 1
	if f.st.ItemInst == nil {
		f.st.ItemInst = map[string]uint32{}
	}
	f.st.ItemInst["LS03054S"] = 9001

	openShoulong(f.st, f.actor, summonHandler{Cfg: f.cfg}, 9001)
	if len(f.st.Summons) != 1 {
		t.Fatalf("应开出一只灵兽，实得 %d", len(f.st.Summons))
	}
	s := &f.st.Summons[0]
	prop := summonpkg.SummonProp(s.TypeID)
	if prop.Race != "魔" {
		t.Fatalf("魔族兽笼开出了 race=%q 的灵兽（typeid=%d）", prop.Race, s.TypeID)
	}
	if prop.Rarity != 2 {
		t.Fatalf("稀有兽笼开出了 rarity=%d 的灵兽（typeid=%d），期望 2", prop.Rarity, s.TypeID)
	}
	if s.Grow != 3 {
		t.Fatalf("成长档应写入 Grow=3，实得 %d", s.Grow)
	}
	// 用户口径 2026-12-13：兽笼开出的灵兽初始等级固定 1 级（境界随等级=1）；
	// 图鉴境界只决定技能库范围，不再抬高初始等级。
	if s.Grade != 1 || s.Jingjie != 1 {
		t.Fatalf("初始等级应为 1/1，实得 grade=%d jingjie=%d", s.Grade, s.Jingjie)
	}
	// 点亮 ≠ 装孔：上方点亮列表非空、下方技能孔为空。
	if len(s.SkillLib) == 0 {
		t.Fatal("点亮列表为空，开出的灵兽没有学会任何技能")
	}
	// 点亮范围 = 解锁境界 ≤ 灵兽自身境界（超过该境界的技能不点亮）。
	limit := prop.Jingjie
	if limit < 1 {
		limit = 1
	}
	maxJj := uint32(0)
	for _, base := range s.SkillLib {
		if jj, ok := fs2server.SummonSkillJingjie(base); ok && jj > maxJj {
			maxJj = jj
		}
	}
	if maxJj < 1 || maxJj > limit {
		t.Fatalf("点亮技能最高境界=%d，应在 1..%d（灵兽自身境界）", maxJj, limit)
	}
	if len(s.SkillLib) > 6 {
		t.Fatalf("点亮技能 %d 个，不得超过 6 个", len(s.SkillLib))
	}
	// 开出来即可用：已激活栏只落在已解锁孔位（grow=3 → 孔 1/2/4）。
	if len(s.Skills) == 0 {
		t.Fatal("开出的灵兽已激活栏为空，应按已解锁孔位装上主动技能")
	}
	for i, v := range s.Skills {
		if v == "" {
			continue
		}
		if !fs2server.SummonSkillSlotUnlocked(s, i+1) {
			t.Fatalf("技能 %q 落在未解锁孔位 %d（grow=%d jingjie=%d）", v, i+1, s.Grow, s.Jingjie)
		}
	}
}

// TestOpenShoulongRejectsLowPlayerJingjie 用户口径 2026-12-13：玩家境界 < 携带境界时
// 拒绝开启 —— 不产出灵兽、不扣兽笼，提示“境界不足，无法开启”。
// 否则点亮技能会落在玩家还看不见的境界页签里，预览与实物也对不上。
func TestOpenShoulongRejectsLowPlayerJingjie(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons = nil
	f.st.FightSummonID = 0
	// 灵虚笼 + 缘生角色。
	f.st.Level = 1
	f.st.JIngjie = fs2server.JingjieByLevel(f.st.Level)
	f.st.Items["LS03054S"] = 1
	if f.st.ItemInst == nil {
		f.st.ItemInst = map[string]uint32{}
	}
	f.st.ItemInst["LS03054S"] = 9001

	openShoulong(f.st, f.actor, summonHandler{Cfg: f.cfg}, 9001)
	if len(f.st.Summons) != 0 {
		t.Fatalf("境界不足不应开出灵兽，实得 %d 只", len(f.st.Summons))
	}
	if got := f.st.Items["LS03054S"]; got != 1 {
		t.Fatalf("开笼被拒不应扣兽笼，实得 %d 个", got)
	}
}

// TestSummonShoulongPreviewNoGateForOwnJingjie 缘生角色点缘生兽笼：
// 预览必须给出结果（不再弹「境界不足」，用户 2026-12-13 反馈），开笼也必须成功。
func TestSummonShoulongPreviewNoGateForOwnJingjie(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["LS01011"] = 1 // 缘生 · 仙灵 · 常见
	f.st.Level = 1
	f.st.JIngjie = fs2server.JingjieByLevel(f.st.Level)
	f.st.Normalize()

	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "LS01011" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("兽笼实例未生成：%+v", f.st.BagStacks)
	}

	f.call(t, 455, []interface{}{int32(instID)})
	first := f.frameArgs(t, 421, f.nextFrame(t, 421))
	typeID := uint32(first[0].(int32))
	if jj := summonpkg.SummonProp(typeID).Jingjie; jj != 1 {
		t.Fatalf("缘生笼预览出的灵兽类型 %d 境界=%d，期望 1", typeID, jj)
	}

	f.call(t, 466, []interface{}{int32(instID)})
	if len(f.st.Summons) != 3 {
		t.Fatalf("缘生角色开缘生兽笼应成功，灵兽数=%d want 3", len(f.st.Summons))
	}
	if got := f.st.Items["LS01011"]; got != 0 {
		t.Fatalf("开笼成功应扣兽笼，实得 %d 个", got)
	}
}
