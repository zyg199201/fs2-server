package fs2server

// xk_fidelity_test.go —— 西昆仑技能实战保真修复的守卫测试（实施计划 Task 4）。
//
// 依据：
//   - 设计：docs/superpowers/specs/2026-12-02-xikunlun-combat-fidelity-design.md
//   - 计划：docs/superpowers/plans/2026-12-02-xikunlun-combat-fidelity.md（Task 4）
//
// 七项守卫与设计条款的对应：
//  1. TestXuliAllOne              设计 §2.4（蓄力技 xuli 统一为 1，含挽歌 141080）；
//  2. TestAoEFirstTargetSelected  设计 §2.2（AOE 点选目标为首选单位，全门派硬规则）；
//  3. TestStarHealSingleLowest    设计 §4 块 C（星落只治血量最少 1 个单位；治疗目标不进 3）；
//  4. TestChargeSkillPoseAndRelease 设计 §2.3/§4 块 B（姿势组无 13、回合末释放、51 清除）；
//  5. TestStarHealIncludesDotDealt 设计 §2.5/§4 块 D（口径 A：DOT 跳伤计入 30% 转化）；
//  6. TestSkillFormulaIndexInBounds 设计 §4 块 I（143070 公式索引越界守卫）；
//  7. TestIQiangfengNormalize     设计 §4 块 H（旧档 Normalize 后 iQiangfeng=982）。
//
// 实现并行进行期间：未落地接口的测试先以 t.Skip 占位（函数体不引用未定义符号，
// 保证测试包可编译），实现落地后改为真实断言——见文件末尾两个占位测试。

import (
	"encoding/json"
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- 1. TestXuliAllOne ----------

// xkXuliEntry 只取 xuli 字段：数据守卫直接读 skills_data.json 原文——Go 侧
// SkillData 结构体是否携带 xuli 由实现决定，数据层断言不能依赖它。
type xkXuliEntry struct {
	Xuli *int `json:"xuli"`
}

func xkXuliDesc(v *int) string {
	if v == nil {
		return "<缺失>"
	}
	return strconv.Itoa(*v)
}

// TestXuliAllOne 守卫蓄力字段数据（设计 §2.4/§5；挽歌口径经用户 2026-12-02
// 更正：**挽歌不是蓄力技能**，数据已撤销 141080 及其各级 xuli）：
//   - skills_data.json 中所有出现的 xuli 必须为 1（其余 45 个蓄力技统一）；
//   - 挽歌 141080 及 1410801~04 **不得带 xuli 或必须为 0**（用户更正，防止
//     数据回退成"挽歌蓄力"）。
func TestXuliAllOne(t *testing.T) {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/skills_data.json")
	if err != nil {
		t.Fatalf("读 skills_data.json 失败: %v", err)
	}
	var file struct {
		ByID    map[string]xkXuliEntry `json:"by_id"`
		ByGroup map[string]xkXuliEntry `json:"by_group"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("解析 skills_data.json 失败: %v", err)
	}
	nonZero := 0
	// 2026-12-03 八景宫保真：碎镜 161040 客户端各级 xuli=0（非蓄力技），
	// 数据组级/1 级由 1 改为 0——0 仅允许该组（防其他蓄力技误删标记）。
	zeroAllowed := func(id string) bool {
		g := id
		if len(id) >= 6 {
			g = id[:6]
		}
		return g == "161040"
	}
	check := func(where, id string, e xkXuliEntry) {
		if e.Xuli == nil {
			return
		}
		nonZero++
		if *e.Xuli == 0 && zeroAllowed(id) {
			return
		}
		if *e.Xuli != 1 {
			t.Errorf("%s %s 的 xuli=%d，设计口径：蓄力技统一为 1，非蓄力 161040 组为 0", where, id, *e.Xuli)
		}
	}
	for id, e := range file.ByID {
		check("by_id", id, e)
	}
	for id, e := range file.ByGroup {
		check("by_group", id, e)
	}
	if nonZero == 0 {
		t.Fatal("skills_data.json 中没有任何 xuli 字段：蓄力技数据未写入（设计 §5 数据变更清单）")
	}
	// 挽歌 141080 不是蓄力技（用户 2026-12-02 更正）：组级与各级均不得带 xuli>0。
	if e, ok := file.ByGroup["141080"]; ok && e.Xuli != nil && *e.Xuli != 0 {
		t.Errorf("by_group.141080（挽歌）不是蓄力技，xuli 应缺失或为 0，实得 %s", xkXuliDesc(e.Xuli))
	}
	for _, id := range []string{"1410801", "1410802", "1410803", "1410804"} {
		if e, ok := file.ByID[id]; ok && e.Xuli != nil && *e.Xuli != 0 {
			t.Errorf("by_id.%s（挽歌）不是蓄力技，xuli 应缺失或为 0，实得 %s", id, xkXuliDesc(e.Xuli))
		}
	}
}

// ---------- 2. TestAoEFirstTargetSelected ----------

// TestAoEFirstTargetSelected 守卫 AOE 点选目标硬规则（设计 §2.2/§4 块 A）：
// 敌方群体 sort 技以玩家点选目标为首选单位，其余按 by/order 补 count-1。
// 构造 5 敌 + 点选"最慢"目标——若不强制点选优先，速度降序截断会把点选目标
// 挤出前 4 名（这正是修复前的缺陷形态）。
func TestAoEFirstTargetSelected(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	// 5 敌（newAttackCtx 已有 900001 order13 / 900002 order8），补 3 只。
	for _, e := range []struct {
		id    int32
		order int32
		speed uint64
	}{
		{900003, 18, 400},
		{900004, 12, 300},
		{900005, 14, 200},
	} {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		src.hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.attrs[e.id] = map[string]uint64{"iSpeed": e.speed}
	}
	// 点选目标 900001（order13）最慢，900002 最快。
	src.attrs[900001] = map[string]uint64{"iSpeed": 100}
	src.attrs[900002] = map[string]uint64{"iSpeed": 500}
	// 走真实数据解析路径：归一化必须发生在 parseTargetSpec 之后（设计 §4 块 A）。
	spec := parseTargetSpec(map[string]any{
		"side": "enemy", "selector": "sort", "by": "speed", "order": "desc",
		"count": float64(4),
	})
	if spec == nil {
		t.Fatal("parseTargetSpec 返回 nil")
	}
	if !spec.IncludeSelected {
		t.Error("敌方 sort 技能未强制 IncludeSelected=true（设计 §4 块 A 归一化缺失）")
	}
	ids := resolveTargets(ctx, spec, 100001, 2, 13)
	if len(ids) != 4 {
		t.Fatalf("5 敌 count=4 应返回 4 个目标，实得 %v", ids)
	}
	if ids[0] != 900001 {
		t.Errorf("点选目标 900001 必须位于结果首位（其余按速度降序），实得 %v", ids)
	}
	// 其余 3 席按 iSpeed 降序：900002(500)/900003(400)/900004(300)，900005(200) 落选。
	for i, want := range []int32{900002, 900003, 900004} {
		if ids[i+1] != want {
			t.Errorf("第 %d 席应补速度第 %d 名 %d，实得 %v", i+2, i+1, want, ids)
		}
	}
}

// ---------- 3. TestStarHealSingleLowest ----------

// TestStarHealSingleLowest 守卫星落治疗目标（设计 §4 块 C）：
//   - 数据：141020 heal 段 target 必须 count=1 / ally / sort / hp_percent asc；
//   - 行为：resolveTargets 只返回 1 个且为 hp_percent 最低的己方单位；
//   - 表现：ComposeCast 产出的 3 受击列表只含伤害目标，治疗目标不得进入
//     （修复"星落动画挂自己身上"）。
func TestStarHealSingleLowest(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["141020"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.141020（星落）")
	}
	var healDef *skillpkg.EffectDef
	for i := range grp.EffectDefs {
		if grp.EffectDefs[i].Type == "heal" {
			healDef = &grp.EffectDefs[i]
			break
		}
	}
	if healDef == nil {
		t.Fatal("141020 没有 heal 效果声明（星落 30% 转化治疗段缺失）")
	}
	spec := parseTargetSpec(mapOf(healDef.Params["target"]))
	if spec == nil {
		t.Fatal("141020 heal 段缺 target 声明")
	}
	if spec.Side != "ally" || spec.Selector != "sort" || spec.By != "hp_percent" ||
		spec.Order != "asc" || spec.Count != 1 {
		t.Errorf("141020 heal target 应为 ally/sort/hp_percent/asc/count=1，实得 %+v", spec)
	}

	// 行为：己方 3 单位 hp_percent 分别 100% / 10% / 50%，只治 10% 的那个。
	healCtx := NewTurnCtx()
	healCtx.RegisterAt(100001, UnitHero, 1, 8)
	healCtx.RegisterAt(100002, UnitHero, 1, 9)
	healCtx.RegisterAt(100003, UnitSummon, 1, 10)
	healCtx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{},
		hps: map[int32][2]int32{
			100001: {12800, 12800}, // 100%
			100002: {100, 1000},    // 10%（最低）
			100003: {500, 1000},    // 50%
		},
	})
	ids := resolveTargets(healCtx, spec, 100001, 2, 13)
	if len(ids) != 1 {
		t.Fatalf("星落 heal 目标应只返回 1 个单位，实得 %v", ids)
	}
	if ids[0] != 100002 {
		t.Errorf("星落 heal 应选 hp_percent 最低的 100002(10%%)，实得 %d", ids[0])
	}

	// 表现：真实施放 → compose → 3 列表。施法者玩家 100001，技能 1410203。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1410203}
	src.attrs[100001]["iQiangfeng"] = 982
	src.hps[100002] = [2]int32{100, 1000} // 己方最低血量单位（治疗目标）
	ctx.RegisterAt(100002, UnitHero, 1, 9)
	// 敌方补到 5 只（点选 900001 最慢），供星落 sort speed desc count=4 解析。
	for _, e := range []struct {
		id    int32
		order int32
		speed uint64
	}{
		{900003, 18, 400},
		{900004, 12, 300},
		{900005, 14, 200},
	} {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		src.hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.attrs[e.id] = map[string]uint64{"iSpeed": e.speed}
	}
	src.attrs[900001] = map[string]uint64{"iSpeed": 100}
	src.attrs[900002] = map[string]uint64{"iSpeed": 500}

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1410203", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("星落 1410203 Resolve 失败: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatal("星落 Resolve 未产出动作组")
	}
	dmgTargets := map[int32]bool{}
	healTargets := map[int32]bool{}
	for _, r := range plans[0].Groups[0].Rows {
		if r.Kind != "hp" {
			continue // 扣蓝行走 5 加法，不进 3 受击列表
		}
		switch {
		case r.Value < 0:
			dmgTargets[r.Target] = true
		case r.Value > 0:
			healTargets[r.Target] = true
		}
	}
	if len(dmgTargets) == 0 {
		t.Fatal("星落没有伤害行（dot instant 未结算）")
	}
	cmds, err := ComposeCast(&plans[0], mustFightTables(t))
	if err != nil {
		t.Fatalf("ComposeCast 失败: %v", err)
	}
	hitSet := map[int32]bool{}
	for _, c := range cmds {
		if len(c) == 0 || c[0] != 3 {
			continue
		}
		for _, x := range c[1:] {
			if id, ok := x.(int32); ok {
				hitSet[id] = true
			}
		}
	}
	for id := range healTargets {
		if hitSet[id] {
			t.Errorf("治疗目标 %d 进入了 3 受击列表——星落治疗动画会挂在自己身上（设计 §4 块 C）", id)
		}
	}
	for id := range dmgTargets {
		if !hitSet[id] {
			t.Errorf("伤害目标 %d 不在 3 受击列表（受击表现丢失）", id)
		}
	}
}

// ---------- 4. TestChargeSkillPoseAndRelease ----------

// xkFrameView 一帧 321 命令流的解析视图（帧序号 + 段集合 + 关键命令标记）。
type xkFrameView struct {
	idx   int
	segs  map[string]bool
	has13 bool
	has12 bool
	has20 bool
}

// xkParseFrames 把抓包帧解析成命令流视图（只保留 321 战斗消息）。
func xkParseFrames(frames [][]byte) []xkFrameView {
	views := make([]xkFrameView, 0, len(frames))
	for i, p := range frames {
		payload := fightMsgPayload(p)
		if payload == "" {
			continue
		}
		fv := xkFrameView{idx: i, segs: map[string]bool{}}
		for _, seg := range strings.Split(payload, ";") {
			fv.segs[seg] = true
			if strings.HasPrefix(seg, "13,") {
				fv.has13 = true
			}
			if strings.HasPrefix(seg, "12,") {
				fv.has12 = true
			}
			if seg == "20" {
				fv.has20 = true
			}
		}
		views = append(views, fv)
	}
	return views
}

// xkFrameSummary 帧流摘要（失败信息用：每帧命令段列表）。
func xkFrameSummary(views []xkFrameView) string {
	parts := make([]string, 0, len(views))
	for _, v := range views {
		segs := make([]string, 0, len(v.segs))
		for s := range v.segs {
			segs = append(segs, s)
		}
		parts = append(parts, strings.Join(segs, ";"))
	}
	return strings.Join(parts, "｜")
}

// TestChargeSkillPoseAndRelease 守卫蓄力机制（设计 §2.3/§4 块 B、计划 Task 3 Step 2/3）：
//   - 蓄力技施放当回合产出「姿势组」：含 50,self,xuli,999，且**无 13/12**
//     （客户端蓄力特效来自 xuli 状态本身）；
//   - 回合末（全部动作含敌方反击之后、20 之前）产出「释放组」：含 13 放法
//     与 51,self,xuli 清蓄力状态；
//   - 姿势组先于释放组（特效从本回合开始一直挂到释放）。
//
// 用碎镜 1610403（by_group/by_id 真实 xuli=1 的蓄力技，damage 段可构建释放组）
// 走完整 325 链路；本测试只验证帧结构，不关心效果数值。
// 注：挽歌 141080 经用户 2026-12-02 更正为**非蓄力技**，不再用于本用例；
// 万虫蛊 1310803 的 spend 会触发 TurnCtx.SpendResource 的 nil map panic
// （已作为既有 P0 上报并由 Lead 修复）；凌梦 1420803 是纯控制技，会暴露
// 「无伤害行的蓄力释放组被误判打空、不发 13」的问题（已单独上报），
// 故此处选带伤害段的碎镜，聚焦姿势/释放帧结构。
func TestChargeSkillPoseAndRelease(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	// 2026-12-03：碎镜 161040 已按客户端 desc 修正为非蓄力技，蓄力样本改用
	// 火葬 1510803（客户端 xuli=1），仍聚焦姿势/释放帧结构。
	sess.actor.State.Skills = []uint32{1510803} // 火葬 3 级（蓄力技）
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)

	uid := int32(sess.actor.State.UID)
	uidStr := strconv.FormatInt(int64(uid), 10)
	if !srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1510803", "2", "13")) {
		t.Fatal("325 蓄力技指令未被战斗链路处理")
	}
	frames := drainFrames(ch, 200*time.Millisecond)
	views := xkParseFrames(frames)
	if len(views) == 0 {
		t.Fatal("发 325 后没有战斗命令流")
	}

	poseSeg := "50," + uidStr + ",xuli,999"
	releaseClearSeg := "51," + uidStr + ",xuli"
	poseIdx, releaseIdx, twentyIdx := -1, -1, -1
	for i, fv := range views {
		// 姿势组特征：带 xuli,999 状态行且无 13/12（不是一次完整施法）。
		if poseIdx < 0 && fv.segs[poseSeg] && !fv.has13 && !fv.has12 {
			poseIdx = i
		}
		// 释放组特征：一次完整放法（13）且同帧清 xuli。
		if releaseIdx < 0 && fv.has13 && fv.segs[releaseClearSeg] {
			releaseIdx = i
		}
		if fv.has20 {
			twentyIdx = i // 取最后一个 20（释放所在第 2 回合的收尾）
		}
	}
	if poseIdx < 0 {
		t.Fatalf("未找到蓄力姿势组（应含 %q 且无 13/12）；帧流：%s", poseSeg, xkFrameSummary(views))
	}
	if releaseIdx < 0 {
		t.Fatalf("未找到蓄力释放组（应含 13 与 %q）；帧流：%s", releaseClearSeg, xkFrameSummary(views))
	}
	if poseIdx > releaseIdx {
		t.Errorf("蓄力姿势组（第 %d 条 321）应先于释放组（第 %d 条），实得顺序颠倒", poseIdx, releaseIdx)
	}
	// 2026-12-03 语义修正：释放发生在下一回合开始（姿势之后），且在该回合
	// 20 收尾之前。
	if twentyIdx >= 0 && releaseIdx > twentyIdx {
		t.Errorf("蓄力释放组（第 %d 条 321）应在回合收尾 20（第 %d 条）之前", releaseIdx, twentyIdx)
	}
}

// ---------- 5. TestStarHealIncludesDotDealt ----------

// xkRowsHP 汇总一个动作组的 hp 行：负值=伤害合计，正值=治疗合计
// （扣蓝行 Kind=mp 不计入）。
func xkRowsHP(g ActionGroup) (dmg, heal int64) {
	for _, r := range g.Rows {
		if r.Kind != "hp" {
			continue
		}
		if r.Value < 0 {
			dmg += int64(-r.Value)
		} else {
			heal += int64(r.Value)
		}
	}
	return dmg, heal
}

// TestStarHealIncludesDotDealt 守卫星落 30% 转化口径（设计 §2.5/§4 块 D、
// 计划 Task 3 Step 6；口径经用户/Lead 2026-12-02 真机反馈后二次调整）：
//   - 星落 DOT 施放回合即时 1 跳 + 之后**每回合末都跳伤**（共 turns 跳；turns=4
//     → 5 跳），取消此前"instant 首轮 tick 跳过"的临时口径；
//   - 每次跳伤**即时**按 heal 段 ratio 转化治疗（不再等到期一次结）；施放回合
//     即时首跳的转化仍由施放时 heal 段结算。
//
// 本用例场景：斩妖战单敌、iQiangfeng 固定 0（单跳 (0+982)/3 → round 327，与
// 20:38 实战样本同口径）：即时 1 跳 327 + tick 4 跳 327 = 总伤害 1635；
// 转化治疗 = round(327×0.3)=98（施放）+ 4×98（每回合末）= 490
// （分段取整；round(1635×0.3)=490.5，与 490 的差为两侧各自取整所致）。
func TestStarHealIncludesDotDealt(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.Skills = []uint32{1410203} // 星落 3 级
	// iQiangfeng 固定 0（Lead 口径 / 20:38 样本）：单跳 327。
	// Normalize 已补 982，这里显式覆盖以锁定验收数字 327/1635。
	sess.actor.State.Attrs["iQiangfeng"] = 0
	srv.Fight().StartFight(sess, true) // 斩妖战：单敌
	drainFrames(ch, 80*time.Millisecond)

	fs := sess.battle
	uid := int32(sess.actor.State.UID)
	tables := mustFightTables(t)
	if len(fs.Enemies) != 1 {
		t.Fatalf("斩妖战应有 1 个敌人，实得 %d", len(fs.Enemies))
	}
	// 直接走 handler 产出施放计划（跳过 325 回合结算，隔离敌方反击干扰）。
	plans, err := skillHandler{}.Resolve(fs.Ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1410203", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("星落 1410203 Resolve 失败: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatal("星落 Resolve 未产出动作组")
	}
	// 施放即登记 1 条 DOT（星落 turns=4），并已结算即时首跳 + 即时 30% 治疗。
	if len(fs.Ctx.Lingers) != 1 {
		t.Fatalf("星落应登记 1 条 DOT，实得 %d（%+v）", len(fs.Ctx.Lingers), fs.Ctx.Lingers)
	}
	if !srv.Fight().castPlan(sess, &plans[0], tables) {
		t.Fatal("星落施放流下发失败")
	}
	drainFrames(ch, 20*time.Millisecond)

	const (
		wantInstant     = int64(327)  // (iQiangfeng 0 + 982)/3 = 327.33 → round 327
		wantTickHits    = 4           // turns=4：施放即时 1 跳 + 之后每回合末各 1 跳
		wantTotal       = int64(1635) // 5 跳 × 327
		wantHeal        = int64(490)  // 施放 98 + tick 4×98
		wantHealPerTick = int64(98)   // round(327 × 0.3)
	)
	instantDmg, instantHeal := xkRowsHP(plans[0].Groups[0])
	if instantDmg != wantInstant {
		t.Fatalf("星落即时伤害应为 %d（(0+982)/3），实得 %d（iQiangfeng 未固定为 0？）", wantInstant, instantDmg)
	}
	if instantHeal != wantHealPerTick {
		t.Errorf("施放回合即时转化应为 %d（round(327×0.3)），实得 %d", wantHealPerTick, instantHeal)
	}
	dmgTotal, healTotal := instantDmg, instantHeal
	tickHits, tickHealTicks := 0, 0
	for len(fs.Ctx.Lingers) > 0 {
		if tickHits > 8 {
			t.Fatalf("星落 DOT 超过 8 回合未到期，剩余 %+v", fs.Ctx.Lingers)
		}
		tickHits++
		p := srv.Fight().tickLingers(sess, tables)
		if p == nil {
			t.Fatalf("第 %d 次 tickLingers 返回 nil（DOT 结算流下发失败）", tickHits)
		}
		d, h := xkRowsHP(p.Groups[0])
		dmgTotal += d
		healTotal += h
		if d > 0 {
			// 新口径：每次跳伤都应即时转化治疗（不再等到期一次结）。
			if h != wantHealPerTick {
				t.Errorf("第 %d 跳（伤害 %d）即时转化治疗应为 %d，实得 %d", tickHits, d, wantHealPerTick, h)
			}
			if h > 0 {
				tickHealTicks++
			}
		}
	}
	if tickHits != wantTickHits {
		t.Errorf("星落回合末跳伤次数应为 turns=%d，实得 %d", wantTickHits, tickHits)
	}
	if tickHealTicks != wantTickHits {
		t.Errorf("每回合末跳伤都应即时转化治疗：应有 %d 次，实得 %d 次", wantTickHits, tickHealTicks)
	}
	if dmgTotal != wantTotal {
		t.Errorf("星落总伤害应为 %d（5 跳×327），实得 %d", wantTotal, dmgTotal)
	}
	if healTotal != wantHeal {
		t.Errorf("星落转化治疗合计应为 %d（施放 98 + tick 4×98），实得 %d", wantHeal, healTotal)
	}
}

// ---------- 6. TestSkillFormulaIndexInBounds ----------

// xkFormulaRef 一条公式索引引用（错误定位用）。
type xkFormulaRef struct {
	key string
	idx int
}

// xkCollectFormulaRefs 递归收集效果声明里的公式索引（含 on_death/span/trigger
// 嵌套与 * _formula 变体；字符串公式属已解析产物，跳过）。
func xkCollectFormulaRefs(node any, refs *[]xkFormulaRef) {
	switch v := node.(type) {
	case []skillpkg.EffectDef:
		for _, d := range v {
			xkCollectFormulaRefs(d.Params, refs)
		}
	case map[string]any:
		for k, val := range v {
			if k == "formula" || strings.HasSuffix(k, "_formula") {
				if f, ok := val.(float64); ok {
					*refs = append(*refs, xkFormulaRef{key: k, idx: int(f)})
				}
				continue
			}
			xkCollectFormulaRefs(val, refs)
		}
	case []any:
		for _, x := range v {
			xkCollectFormulaRefs(x, refs)
		}
	}
}

// TestSkillFormulaIndexInBounds 守卫公式索引越界（设计 §4 块 I）：
// 按真实施放路径（resolveSkill 取 by_id 的 per-level formulas，空则回退组级
// formulas）扫描全部 by_group 的 effect_defs 公式索引，越界即红。
//
// 历史靶子 143070 落星：effect_defs 的 dot.formula=1 而 by_id[143070x].formulas
// 曾只有 1 条 → 4 个等级全部施放失败（03_range_142_143 P0）。修复后各级应有
// damage+dot 两条公式。
func TestSkillFormulaIndexInBounds(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	groups, checked := 0, 0
	for gid, grp := range data.ByGroup {
		if grp == nil || len(grp.EffectDefs) == 0 {
			continue
		}
		groups++
		var refs []xkFormulaRef
		xkCollectFormulaRefs(grp.EffectDefs, &refs)
		if len(refs) == 0 {
			continue
		}
		// 组级 effect_defs 被该组每个等级技能共用，逐级按真实 formulas 表验证。
		for sid, info := range data.ByID {
			if info == nil || len(sid) < 6 || sid[:6] != gid {
				continue
			}
			checked++
			formulas := info.Formulas
			if len(formulas) == 0 {
				formulas = grp.Formulas
			}
			for _, r := range refs {
				if r.idx < 0 || r.idx >= len(formulas) {
					t.Errorf("技能 %s（组 %s）%q 公式索引 %d 越界：per-level 公式共 %d 条",
						sid, gid, r.key, r.idx, len(formulas))
				}
			}
		}
	}
	if groups == 0 || checked == 0 {
		t.Fatalf("扫描覆盖为空（组=%d 技能=%d），数据表结构异常", groups, checked)
	}
	// 143070 落星专项：dot.formula=1 必须有第 2 条 per-level 公式承载。
	for _, sid := range []string{"1430701", "1430702", "1430703", "1430704"} {
		info := data.ByID[sid]
		n := 0
		if info != nil {
			n = len(info.Formulas)
		}
		if n < 2 {
			t.Errorf("143070 落星 %s 需要 damage+dot 两条 per-level 公式（dot.formula=1），实得 %d 条", sid, n)
		}
	}
}

// ---------- 7. TestIQiangfengNormalize ----------

// TestIQiangfengNormalize 守卫旧档强系属性回填（2026-12-03 新口径）：
// 60 级旧档（无 iQiangfeng 键）Normalize 后按技能公式档位得到 2000；
// 已有非旧口径值时不得覆盖（不篡改玩家成长数据）。
func TestIQiangfengNormalize(t *testing.T) {
	// 旧档形态：Level=60 但 Attrs 里没有 iQiangfeng（100004 实证缺键）。
	old := &PlayerState{Level: 60, Attrs: map[string]uint64{"iAttack": testIAttack}}
	old.Normalize()
	want := vxPropTierByLevel(60).qiang
	if got := old.Attrs["iQiangfeng"]; got != want {
		t.Fatalf("60 级旧档 Normalize 后 iQiangfeng 应为 %d（60 级公式档位），实得 %d", want, got)
	}
	// 已有值必须保留：Normalize 只重算缺键/旧口径 982，不能覆盖玩家的强风成长。
	grown := &PlayerState{Level: 60, Attrs: map[string]uint64{"iQiangfeng": 300}}
	grown.Normalize()
	if got := grown.Attrs["iQiangfeng"]; got != 300 {
		t.Errorf("已有 iQiangfeng=300 的存档被 Normalize 覆盖为 %d（不得篡改已有值）", got)
	}
}
