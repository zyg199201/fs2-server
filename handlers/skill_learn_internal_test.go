package handlers

import (
	"testing"

	"fs2server"
)

// skill_learn_internal_test.go —— 角色技能学习（645）的替换与扣费校验。
//
// 费用/门槛数据来自客户端 info_skill_config（embed/data/skill_learn_cost.json）：
// 1110102 = 镇国府秘法 2 级，req=21、cost=28、cost_yuanbao=1。

func newSkillLearnActor(st *fs2server.PlayerState) *fs2server.PlayerActor {
	return &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
}

// TestLearnSkillAddsAndReplaces 学习新等级会替换同 base 旧等级，并按 learn_flag=0 扣金钱。
func TestLearnSkillAddsAndReplaces(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:    100009,
		Level:  22,
		Cash:   100,
		Skills: []uint32{1110101}, // 秘法 1 级（同 base 111010）
	}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1110102", int32(0)})

	if len(st.Skills) != 1 || st.Skills[0] != 1110102 {
		t.Fatalf("学习后技能应为 [1110102]，实得 %v", st.Skills)
	}
	if st.Cash != 72 {
		t.Fatalf("应扣 28 金钱，余额 %d", st.Cash)
	}
	// Out 里应至少有一帧（493 删旧 / 490 加新 / 497 列表）。
	if len(a.Out) == 0 {
		t.Fatal("学习后没有任何回包帧")
	}
}

// TestLearnSkillRejectsLevelReq 角色等级不足必须拒绝，且不扣费。
func TestLearnSkillRejectsLevelReq(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 1, Level: 10, Cash: 100}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1110102", int32(0)})
	if len(st.Skills) != 0 || st.Cash != 100 {
		t.Fatalf("等级不足不应学习：skills=%v cash=%d", st.Skills, st.Cash)
	}
}

// TestLearnSkillRejectsNoCash 金钱不足必须拒绝。
func TestLearnSkillRejectsNoCash(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 1, Level: 22, Cash: 10}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1110102", int32(0)})
	if len(st.Skills) != 0 || st.Cash != 10 {
		t.Fatalf("金钱不足不应学习：skills=%v cash=%d", st.Skills, st.Cash)
	}
}

// TestLearnSkillByYuanbao learn_flag=1 走元宝扣费，不动金钱。
func TestLearnSkillByYuanbao(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 1, Level: 22, Yuanbao: 5, Cash: 100}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1110102", int32(1)})
	if len(st.Skills) != 1 {
		t.Fatalf("应学会技能：%v", st.Skills)
	}
	if st.Yuanbao != 4 || st.Cash != 100 {
		t.Fatalf("应扣 1 元宝且不动金钱：yb=%d cash=%d", st.Yuanbao, st.Cash)
	}
}

// TestLearnSkillRejectsSummonSkill 召唤兽技能不经 645（灵兽走 465 元宝领悟）。
func TestLearnSkillRejectsSummonSkill(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 1, Level: 99, Cash: 1000000, Skills: []uint32{6451}}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"6452", int32(0)})
	if len(st.Skills) != 1 || st.Skills[0] != 6451 {
		t.Fatalf("召唤兽技能不应经 645 学习：%v", st.Skills)
	}
}

// TestLearnSkillAllowsOtherDepartOfSameSchool 当前装备系是执言（Depart=12），
// 仍可学习本门派问强系（113）技能——三系共用一份 Skills 表，切武器只换可用系。
// 真机 2026-12-14：镇国府角色面板问强页 9 个技能点"学习"全提示
// "该技能不属于当前职业系"，根因是按当前装备系做全等校验。
func TestLearnSkillAllowsOtherDepartOfSameSchool(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:    100009,
		School: 1,  // 镇国府
		Depart: 12, // 执言（112）
		Level:  22,
		Cash:   100,
	}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1130101", int32(0)})
	if len(st.Skills) != 1 || st.Skills[0] != 1130101 {
		t.Fatalf("同门派其他系技能应可学习，实得 %v", st.Skills)
	}
	if len(a.Out) == 0 {
		t.Fatal("学习后没有任何回包帧")
	}
}

// TestLearnSkillRejectsOtherSchool 跨门派技能仍然拒绝（镇国府角色学玉虚宫 151）。
func TestLearnSkillRejectsOtherSchool(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 100009, School: 1, Depart: 12, Level: 22, Cash: 100}
	a := newSkillLearnActor(st)
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"1510101", int32(0)})
	if len(st.Skills) != 0 || st.Cash != 100 {
		t.Fatalf("跨门派技能不应学习：skills=%v cash=%d", st.Skills, st.Cash)
	}
}

// TestSchoolSkillPrefixes 门派三系前缀集合：镇国府 111/112/113；未知门派 nil。
func TestSchoolSkillPrefixes(t *testing.T) {
	got := fs2server.SchoolSkillPrefixes(&fs2server.PlayerState{School: 1})
	if len(got) != 3 {
		t.Fatalf("镇国府应有 3 个系前缀，实得 %v", got)
	}
	for _, p := range []string{"111", "112", "113"} {
		if !got[p] {
			t.Fatalf("缺系前缀 %s：%v", p, got)
		}
	}
	if fs2server.SchoolSkillPrefixes(&fs2server.PlayerState{School: 99}) != nil {
		t.Fatal("未知门派应返回 nil（不做系校验）")
	}
}
