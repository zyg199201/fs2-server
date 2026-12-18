package fs2server

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// summon_growth_internal_test.go —— 灵兽经验分流与升级。
//
// 用户拍板的归属方式：开启万兽鼎后历练经验 100% 转移（玩家本笔为 0）。
// 类型 1 经验、类型 2 亲密（10:1）、类型 3 存灵葫。

func newGrowthState() (*PlayerState, *SummonInstance) {
	st := &PlayerState{
		UID:      100010,
		BagState: BagState{Items: map[string]uint32{"RW01130": 1, "RW01169": 1}},
	}
	s := NewSummonInstance(10001001, 11011)
	st.Summons = []SummonInstance{s}
	st.FightSummonID = s.SummonID
	return st, &st.Summons[0]
}

func TestSummonGainExp(t *testing.T) {
	_, s := newGrowthState()
	need1 := summonpkg.SummonNextExp(1)

	// 不足一级：只累积经验。
	if left := SummonGainExp(s, need1-1); left != 0 || s.Grade != 1 || s.Exp != need1-1 {
		t.Fatalf("不足一级: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 刚好升级：扣减门槛，等级 +1。
	if left := SummonGainExp(s, 1); left != 0 || s.Grade != 2 || s.Exp != 0 {
		t.Fatalf("刚好升级: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 一次跨两级：2 级门槛 + 1。
	exp := summonpkg.SummonNextExp(2) + 1
	if left := SummonGainExp(s, exp); left != 0 || s.Grade != 3 || s.Exp != 1 {
		t.Fatalf("连升: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 跨境界：60→61 时境界变 4，属性/技能同步重算。
	s.Grade, s.Exp = 60, 0
	SummonGainExp(s, summonpkg.SummonNextExp(60))
	if s.Grade != 61 || s.Jingjie != 4 {
		t.Fatalf("跨境界: grade=%d jingjie=%d", s.Grade, s.Jingjie)
	}
	if s.Att != s.IniAtt+s.ZzAtt*60 {
		t.Fatalf("跨境界属性未重算: att=%d", s.Att)
	}
	// 封顶：119 → 120，剩余经验返回。
	s.Grade, s.Exp = 119, 0
	left := SummonGainExp(s, summonpkg.SummonNextExp(119)+100)
	if s.Grade != 120 || s.Exp != 0 || left != 100 {
		t.Fatalf("封顶: grade=%d exp=%d left=%d", s.Grade, s.Exp, left)
	}
	// 已满级：原样返回，不再累积。
	if left := SummonGainExp(s, 50); left != 50 || s.Exp != 0 {
		t.Fatalf("满级: left=%d exp=%d", left, s.Exp)
	}
}

func TestSummonTrainRouteSplits(t *testing.T) {
	// 类型 1：经验给灵兽，玩家经验由 GrantExp 侧跳过。
	st, s := newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 1
	r := SummonTrainRoute(st, summonpkg.SummonNextExp(1))
	if !r.Routed || !r.LevelUp || !r.ExpChanged || s.Grade != 2 {
		t.Fatalf("type1: routed=%v levelup=%v expchanged=%v grade=%d",
			r.Routed, r.LevelUp, r.ExpChanged, s.Grade)
	}

	// 类型 2：10:1 转亲密。
	st, s = newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 2
	before := s.Qinmi
	r = SummonTrainRoute(st, 105)
	if !r.Routed || s.Qinmi != before+10 || !r.GainQinmi || r.ExpChanged {
		t.Fatalf("type2: routed=%v qinmi=%d expchanged=%v", r.Routed, s.Qinmi, r.ExpChanged)
	}
	if s.Exp != 0 {
		t.Fatalf("type2 不应加经验: exp=%d", s.Exp)
	}

	// 类型 3：存灵葫。
	st, s = newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 3
	r = SummonTrainRoute(st, 777)
	if !r.Routed || st.GourdExp["RW01130"] != 777 {
		t.Fatalf("type3: routed=%v gourd=%d", r.Routed, st.GourdExp["RW01130"])
	}

	// 类型 3 无葫：作废且不报错。
	st, s = newGrowthState()
	delete(st.Items, "RW01130")
	st.TrainSummonID, st.TrainType = s.SummonID, 3
	SummonTrainRoute(st, 777)
	if st.GourdExp["RW01130"] != 0 {
		t.Fatalf("无葫不应存入: %d", st.GourdExp["RW01130"])
	}
}

func TestSummonTrainRouteFallbacks(t *testing.T) {
	// 灵兽失效：清标记，经验回退给玩家（Routed=false）。
	st, _ := newGrowthState()
	st.TrainSummonID, st.TrainType = 99999999, 1
	if r := SummonTrainRoute(st, 100); r.Routed || st.TrainSummonID != 0 {
		t.Fatalf("失效灵兽应回退: routed=%v train=%d", r.Routed, st.TrainSummonID)
	}
	// 类型非法：清标记回退。
	st, s := newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 9
	if r := SummonTrainRoute(st, 100); r.Routed || st.TrainSummonID != 0 {
		t.Fatalf("非法类型应回退: routed=%v train=%d", r.Routed, st.TrainSummonID)
	}
	// 未启用：直接回退。
	st, _ = newGrowthState()
	if r := SummonTrainRoute(st, 100); r.Routed {
		t.Fatal("未启用不应接管")
	}
}

func TestStoreSummonGourdCap(t *testing.T) {
	st := &PlayerState{BagState: BagState{Items: map[string]uint32{"RW01130": 1}}, SummonState: SummonState{GourdExp: map[string]uint64{}}}
	st.GourdExp["RW01130"] = SummonGourdCap - 50
	if got := StoreSummonGourd(st, "RW01130", 100); got != 50 {
		t.Fatalf("只应存入 50，实得 %d", got)
	}
	if got := StoreSummonGourd(st, "RW01130", 1); got != 0 {
		t.Fatalf("已满不应再存，实得 %d", got)
	}
}

func TestGrantExpRoutesToSummon(t *testing.T) {
	st, s := newGrowthState()
	st.Level, st.Exp = 10, 0
	st.TrainSummonID, st.TrainType = s.SummonID, 1
	sess := &session{actor: &PlayerActor{State: st}}

	GrantExp(sess, summonpkg.SummonNextExp(1))
	if st.Exp != 0 || st.Level != 10 {
		t.Fatalf("玩家不应获得经验: level=%d exp=%d", st.Level, st.Exp)
	}
	if s.Grade != 2 {
		t.Fatalf("灵兽未升级: grade=%d", s.Grade)
	}

	// 回退路径：灵兽失效后玩家照常获得经验。
	st.TrainSummonID = 99999999
	GrantExp(sess, 100)
	if st.Exp != 100 {
		t.Fatalf("回退后玩家应获得经验: exp=%d", st.Exp)
	}
}

// TestApplyGrowthKeepsHPRatio 升级后必须**保留血量比例**，不自动回满。
//
// 用户决策（2026-12-07）：炼妖不回满血。旧实现无条件
// `s.HP, s.MP = s.MaxHP, s.MaxMP`，等于每次炼妖都回满。
func TestApplyGrowthKeepsHPRatio(t *testing.T) {
	s := &SummonInstance{
		Grade: 10, Grow: 1, Name: "test", TypeID: 11011,
		IniHP: 100, ZzHP: 100,
		IniMP: 100, ZzMP: 100,
		IniAtt: 10, ZzAtt: 10,
		IniFangyu: 10, ZzFangyu: 10,
		IniSpe: 10, ZzSpe: 10,
		IniQiangfa: 10, ZzQiangfa: 10,
		IniKangfa: 10, ZzKangfa: 10,
		TalentInit: true,
	}
	// 先按 Grade=10 算一次基准
	ApplySummonGrowth(s)
	oldMaxHP := s.MaxHP // 100 + 100*9 = 1000
	// 制造半血
	s.HP = s.MaxHP / 2
	s.MP = s.MaxMP / 4
	halfHP, quarterMP := s.HP, s.MP

	// 升一级：MaxHP 变成 100 + 100*10 = 1100
	s.Grade++
	ApplySummonGrowth(s)

	if s.MaxHP <= oldMaxHP {
		t.Fatalf("升级后 MaxHP 应该变大：%d -> %d", oldMaxHP, s.MaxHP)
	}
	if s.HP == s.MaxHP {
		t.Fatal("升级不应回满血（用户明确要求）")
	}
	// 比例保持：halfHP/oldMaxHP == newHP/newMaxHP
	wantHP := uint32(uint64(halfHP) * uint64(s.MaxHP) / uint64(oldMaxHP))
	if diff := int64(s.HP) - int64(wantHP); diff < -1 || diff > 1 {
		t.Fatalf("血量比例未保持：HP=%d 期望≈%d（%d/%d -> ?/%d）",
			s.HP, wantHP, halfHP, oldMaxHP, s.MaxHP)
	}
	if s.MP > s.MaxMP {
		t.Fatalf("MP 溢出上限：%d > %d", s.MP, s.MaxMP)
	}
	_ = quarterMP
}

// TestApplyGrowthFullHPStaysFull 满血升级后仍是满血。
func TestApplyGrowthFullHPStaysFull(t *testing.T) {
	s := &SummonInstance{
		Grade: 5, Grow: 1, Name: "t", TypeID: 11011,
		IniHP: 100, ZzHP: 50, IniMP: 100, ZzMP: 50,
		IniAtt: 10, ZzAtt: 5, IniFangyu: 10, ZzFangyu: 5,
		IniSpe: 10, ZzSpe: 5, IniQiangfa: 10, ZzQiangfa: 5,
		IniKangfa: 10, ZzKangfa: 5, TalentInit: true,
	}
	ApplySummonGrowth(s)
	if s.HP != s.MaxHP {
		t.Fatalf("新实例应满血：%d/%d", s.HP, s.MaxHP)
	}
	s.Grade++
	ApplySummonGrowth(s)
	if s.HP != s.MaxHP {
		t.Fatalf("原本满血，升级后应仍满血：%d/%d", s.HP, s.MaxHP)
	}
}

// TestApplyGrowthNewInstanceFull 首次构造（oldMaxHP==0）必须满血。
func TestApplyGrowthNewInstanceFull(t *testing.T) {
	s := &SummonInstance{
		Grade: 1, Grow: 1, Name: "n", TypeID: 11011,
		IniHP: 140, ZzHP: 70, IniMP: 140, ZzMP: 45,
		IniAtt: 140, ZzAtt: 76, IniFangyu: 140, ZzFangyu: 45,
		IniSpe: 140, ZzSpe: 56, IniQiangfa: 140, ZzQiangfa: 32,
		IniKangfa: 140, ZzKangfa: 30, TalentInit: true,
	}
	ApplySummonGrowth(s)
	if s.HP != 140 || s.MaxHP != 140 {
		t.Fatalf("1 级新实例应为 140/140，实际 %d/%d", s.HP, s.MaxHP)
	}
}

// TestNormalizeKeepsStoragePos Normalize 不能把 Pos==0（仓库态）重排回携带栏位。
//
// 真机风险：state.go 的重排判断是 `p < 1 || p > len || posSeen[p]`，
// Pos==0 会命中 `p < 1`，导致仓库存取的灵兽每次登录被拉回携带列表，
// 仓储功能等于白做。
func TestNormalizeKeepsStoredSummon(t *testing.T) {
	st := &PlayerState{UID: 1}
	st.Summons = []SummonInstance{
		{SummonID: 1, TypeID: 11011, Pos: 1, Grade: 10, Grow: 1, Name: "a", TalentInit: true,
			IniHP: 100, ZzHP: 10, IniMP: 100, ZzMP: 10, IniAtt: 10, ZzAtt: 1,
			IniFangyu: 10, ZzFangyu: 1, IniSpe: 10, ZzSpe: 1,
			IniQiangfa: 10, ZzQiangfa: 1, IniKangfa: 10, ZzKangfa: 1},
		{SummonID: 2, TypeID: 11011, Pos: 0, Grade: 10, Grow: 1, Name: "b", TalentInit: true, // 仓库
			IniHP: 100, ZzHP: 10, IniMP: 100, ZzMP: 10, IniAtt: 10, ZzAtt: 1,
			IniFangyu: 10, ZzFangyu: 1, IniSpe: 10, ZzSpe: 1,
			IniQiangfa: 10, ZzQiangfa: 1, IniKangfa: 10, ZzKangfa: 1},
	}
	st.Normalize()

	if st.Summons[0].Pos != 1 {
		t.Fatalf("携带态 Pos 应保持 1，实际 %d", st.Summons[0].Pos)
	}
	if st.Summons[1].Pos != 0 {
		t.Fatalf("仓库态 Pos 应保持 0（不能被重排回携带），实际 %d", st.Summons[1].Pos)
	}
}

// TestNormalizeRepairsDuplicateCarriedPos 携带态重复栏位仍要被修正（旧行为不能丢）。
func TestNormalizeRepairsDuplicateCarriedPos(t *testing.T) {
	st := &PlayerState{UID: 2}
	mk := func(id uint32, pos int32) SummonInstance {
		return SummonInstance{SummonID: id, TypeID: 11011, Pos: pos, Grade: 10, Grow: 1,
			Name: "x", TalentInit: true,
			IniHP: 100, ZzHP: 10, IniMP: 100, ZzMP: 10, IniAtt: 10, ZzAtt: 1,
			IniFangyu: 10, ZzFangyu: 1, IniSpe: 10, ZzSpe: 1,
			IniQiangfa: 10, ZzQiangfa: 1, IniKangfa: 10, ZzKangfa: 1}
	}
	st.Summons = []SummonInstance{mk(1, 1), mk(2, 1), mk(3, 0)} // 1 重复 + 一只在仓库
	st.Normalize()

	seen := map[int32]bool{}
	for _, s := range st.Summons {
		if s.Pos == 0 {
			continue
		}
		if seen[s.Pos] {
			t.Fatalf("携带栏位仍重复：%d", s.Pos)
		}
		seen[s.Pos] = true
	}
	// 仓库那只必须还是 0
	if st.Summons[2].Pos != 0 {
		t.Fatalf("仓库态被重排：%d", st.Summons[2].Pos)
	}
}

// TestGrowthKeepsLearnedSkills 升级/重算不得抹掉已学会与已装备的技能。
//
// 这是「技能融合」能生效的前提：ApplySummonGrowth 会在升级、炼妖、融合、
// 涅槃、登录 Normalize 等所有路径被调用，早先它无条件覆盖
// Skills/SkillLib/TalentSkills，导致融合学到的技能立刻丢失。
func TestGrowthKeepsLearnedSkills(t *testing.T) {
	s := &SummonInstance{
		Grade: 10, Grow: 1, Name: "t", TypeID: 11011, TalentInit: true,
		IniHP: 100, ZzHP: 10, IniMP: 100, ZzMP: 10, IniAtt: 10, ZzAtt: 1,
		IniFangyu: 10, ZzFangyu: 1, IniSpe: 10, ZzSpe: 1,
		IniQiangfa: 10, ZzQiangfa: 1, IniKangfa: 10, ZzKangfa: 1,
		// 模拟融合学到的技能 + 玩家装备
		SkillLib:     []string{"fused_a", "fused_b"},
		Skills:       []string{"fused_a"},
		TalentSkills: []string{"fused_talent"},
	}
	ApplySummonGrowth(s)

	wantLib := map[string]bool{"fused_a": true, "fused_b": true}
	if len(s.SkillLib) != 2 {
		t.Fatalf("SkillLib 被覆盖：%v", s.SkillLib)
	}
	for _, v := range s.SkillLib {
		if !wantLib[v] {
			t.Fatalf("SkillLib 混入非预期技能 %q：%v", v, s.SkillLib)
		}
	}
	if len(s.Skills) != 1 || s.Skills[0] != "fused_a" {
		t.Fatalf("Skills 被覆盖：%v", s.Skills)
	}
	if len(s.TalentSkills) != 1 || s.TalentSkills[0] != "fused_talent" {
		t.Fatalf("TalentSkills 被覆盖：%v", s.TalentSkills)
	}

	// 升级后再算一次，仍然保留
	s.Grade++
	ApplySummonGrowth(s)
	if len(s.SkillLib) != 2 || len(s.Skills) != 1 {
		t.Fatalf("升级后技能丢失：lib=%v skills=%v", s.SkillLib, s.Skills)
	}
}

// TestGrowthGeneratesSkillsWhenEmpty 全新实例（SkillLib 空）仍要生成初始技能。
func TestGrowthGeneratesSkillsWhenEmpty(t *testing.T) {
	s := &SummonInstance{
		Grade: 1, Grow: 1, TypeID: 11011, Jingjie: 1, TalentInit: true,
	}
	ApplySummonGrowth(s)
	if len(s.SkillLib) == 0 {
		t.Fatal("空 SkillLib 的新实例应生成初始技能套装")
	}
}

// TestClampSummonTalentCapsToPanelMax 慧根/资质超过面板上限时必须被钳回。
//
// 真机证据（2026-12-12 属性面板）：慧根 153/140、168/140、158/140，
// 资质 89/87、71/56、106/95、82/70 —— 分母就是面板范围，
// 慧根取 info_summon_prop 的 max_init_*，资质取 get_max_summon_zz(…, iGrow)
// 即 SummonZZMax。越界值会被画到进度条之外。
func TestClampSummonTalentCapsToPanelMax(t *testing.T) {
	const typeID = 11014
	cfg := summonpkg.SummonProp(typeID)
	s := &SummonInstance{
		TypeID: typeID, Grade: 60, Grow: 4, TalentInit: true,
		IniHP: 200, IniMP: 200, IniAtt: 200, IniFangyu: 200,
		IniSpe: 200, IniQiangfa: 200, IniKangfa: 200,
		ZzHP: 999, ZzMP: 999, ZzAtt: 999, ZzFangyu: 999,
		ZzSpe: 999, ZzQiangfa: 999, ZzKangfa: 999,
	}
	if !clampSummonTalent(s) {
		t.Fatal("越界数据应被判定为发生钳制")
	}
	if s.IniHP != cfg.Init.HP || s.IniKangfa != cfg.Init.Kang {
		t.Fatalf("慧根未钳到配置上限：%d/%d", s.IniHP, cfg.Init.HP)
	}
	if s.ZzHP != SummonZZMax(cfg.Grow.HP, 4) {
		t.Fatalf("资质未钳到 %d，实际 %d", SummonZZMax(cfg.Grow.HP, 4), s.ZzHP)
	}
	// 合法数据再钳一次不应报变化（幂等）。
	if clampSummonTalent(s) {
		t.Fatal("已在上限内不应再判为发生钳制")
	}
}

// TestSummonSkillSlotUnlocked 技能孔位解锁与客户端同表：
// pos_to_jingjie = {1,3,2,5,3,4,5,6,7,8}，pos_to_grow = {2→2, 4→3}。
func TestSummonSkillSlotUnlocked(t *testing.T) {
	s := &SummonInstance{Grow: 1, Jingjie: 1}
	if !SummonSkillSlotUnlocked(s, 1) {
		t.Fatal("孔位 1（需境界 1）应解锁")
	}
	if SummonSkillSlotUnlocked(s, 2) {
		t.Fatal("孔位 2 需 grow≥2，不应解锁")
	}
	if SummonSkillSlotUnlocked(s, 3) {
		t.Fatal("孔位 3 需境界 2，不应解锁")
	}
	if SummonSkillSlotUnlocked(s, 0) || SummonSkillSlotUnlocked(s, 11) {
		t.Fatal("越界孔位必须视为未解锁")
	}

	s.Grow, s.Jingjie = 2, 2
	if !SummonSkillSlotUnlocked(s, 2) {
		t.Fatal("grow=2 应解锁孔位 2")
	}
	if !SummonSkillSlotUnlocked(s, 3) {
		t.Fatal("境界 2 应解锁孔位 3")
	}
	if SummonSkillSlotUnlocked(s, 4) {
		t.Fatal("孔位 4 需 grow≥3，不应解锁")
	}
	if SummonSkillSlotUnlocked(s, 5) {
		t.Fatal("孔位 5 需境界 3，不应解锁")
	}

	s.Grow, s.Jingjie = 4, 5
	for _, slot := range []int{1, 2, 3, 4, 5, 6, 7} {
		if !SummonSkillSlotUnlocked(s, slot) {
			t.Fatalf("grow=4/境界=5 应解锁孔位 %d", slot)
		}
	}
	for _, slot := range []int{8, 9, 10} {
		if SummonSkillSlotUnlocked(s, slot) {
			t.Fatalf("孔位 %d 需境界 6/7/8，不应解锁", slot)
		}
	}
}

// TestSummonTalentLockCanon 14 项锁定名的归一（正式名 + 模板 tmp 名）。
//
// 回归背景：曾把 iIniAtt 的规范键写成 "iniatt"（少一个 i，正确是 iiniatt），
// 导致客户端锁定「慧根·攻击」后服务端仍判为未知项并重随——真机表现为
// 「显示已锁定却还是随机」。
func TestSummonTalentLockCanon(t *testing.T) {
	pairs := map[string]string{
		"iIniHP": "iinihp", "iInitHp_tmp": "iinihp",
		"iZZHP": "izzhp", "iZZHp_tmp": "izzhp",
		"iIniMP": "iinimp", "iInitMp_tmp": "iinimp",
		"iZZMP": "izzmp", "iZZMp_tmp": "izzmp",
		"iIniAtt": "iiniatt", "iInitAttack_tmp": "iiniatt",
		"iZZAtt": "izzatt", "iZZAttack_tmp": "izzatt",
		"iIniFangYu": "iinifangyu", "iInitDefence_tmp": "iinifangyu",
		"iZZFangYu": "izzfangyu", "iZZDefence_tmp": "izzfangyu",
		"iIniSpe": "iinispe", "iInitSpeed_tmp": "iinispe",
		"iZZSpe": "izzspe", "iZZSpeed_tmp": "izzspe",
		"iIniQiangfa": "iiniqiangfa", "iInitQiangfa_tmp": "iiniqiangfa",
		"iZZQiangfa": "izzqiangfa", "iZZQiangfa_tmp": "izzqiangfa",
		"iIniKangfa": "iinikangfa", "iInitKangfa_tmp": "iinikangfa",
		"iZZKangfa": "izzkangfa", "iZZKangfa_tmp": "izzkangfa",
	}
	for in, want := range pairs {
		if got := summonTalentLockCanon(in); got != want {
			t.Fatalf("canon(%q)=%q want %q", in, got, want)
		}
	}
	if got := summonTalentLockCanon("iFooBar"); got != "" {
		t.Fatalf("未知名字应返回空串，实际 %q", got)
	}
}

// TestRollSummonTalentDraftLockedAll 14 项全部锁定时不应有任何变化。
func TestRollSummonTalentDraftLockedAll(t *testing.T) {
	s := &SummonInstance{
		SummonID: 1, TypeID: 11011, Grow: 1, Grade: 10, TalentInit: true,
		IniHP: 100, IniMP: 90, IniAtt: 80, IniFangyu: 70, IniSpe: 60,
		IniQiangfa: 50, IniKangfa: 40,
		ZzHP: 50, ZzMP: 40, ZzAtt: 30, ZzFangyu: 20, ZzSpe: 10, ZzQiangfa: 5, ZzKangfa: 3,
	}
	locked := map[string]bool{}
	for _, n := range []string{
		"iIniHP", "iZZHP", "iIniMP", "iZZMP", "iIniAtt", "iZZAtt", "iIniFangYu",
		"iZZFangYu", "iIniSpe", "iZZSpe", "iIniQiangfa", "iZZQiangfa", "iIniKangfa", "iZZKangfa",
	} {
		locked[n] = true
	}
	d := RollSummonTalentDraft(s, true, locked)
	if d == nil {
		t.Fatal("草稿不应为 nil")
	}
	if d.IniHP != s.IniHP || d.IniAtt != s.IniAtt || d.IniKangfa != s.IniKangfa ||
		d.ZzHP != s.ZzHP || d.ZzAtt != s.ZzAtt || d.ZzKangfa != s.ZzKangfa {
		t.Fatalf("全部锁定时资质不应变化：draft=%+v", d)
	}
}

// TestNormalizeClampsSummonTalent 存量存档登录时必须被修复且派生属性同步重算。
func TestNormalizeClampsSummonTalent(t *testing.T) {
	const typeID = 11014
	cfg := summonpkg.SummonProp(typeID)
	st := &PlayerState{UID: 3}
	st.Summons = []SummonInstance{{
		SummonID: 301, TypeID: typeID, Pos: 1, Grade: 60, Grow: 4, Name: "旧档",
		Jingjie: 4, TalentInit: true,
		IniHP: 153, IniMP: 168, IniAtt: 153, IniFangyu: 140,
		IniSpe: 158, IniQiangfa: 127, IniKangfa: 126,
		ZzHP: 89, ZzMP: 71, ZzAtt: 106, ZzFangyu: 51,
		ZzSpe: 82, ZzQiangfa: 35, ZzKangfa: 54,
	}}
	st.Normalize()

	s := &st.Summons[0]
	if s.IniHP != cfg.Init.HP || s.IniMP != cfg.Init.MP || s.IniSpe != cfg.Init.Speed {
		t.Fatalf("慧根未钳制：%d/%d/%d", s.IniHP, s.IniMP, s.IniSpe)
	}
	if s.ZzHP != SummonZZMax(cfg.Grow.HP, 4) || s.ZzAtt != SummonZZMax(cfg.Grow.Attack, 4) {
		t.Fatalf("资质未钳制：%d/%d", s.ZzHP, s.ZzAtt)
	}
	// 派生属性必须按钳制后的资质重算，否则面板数值与血条不一致。
	if want := s.IniHP + s.ZzHP*59; s.MaxHP != want {
		t.Fatalf("MaxHP 未按钳制后资质重算：%d 期望 %d", s.MaxHP, want)
	}
	if s.HP > s.MaxHP || s.MP > s.MaxMP {
		t.Fatalf("血量溢出：%d/%d %d/%d", s.HP, s.MaxHP, s.MP, s.MaxMP)
	}
}
