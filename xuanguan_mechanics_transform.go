package fs2server

// xuanguan_mechanics_transform.go —— 实体重建与变身技能（由 xuanguan_mechanics.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"log"
	"math/rand"
)

// xgRebuildEnemy 把已离场的敌方单位原地重建为 hp 点气血（62 登记 → 40 建实体
// → 15 刷血条/蓝条）。
//
// 客户端执行 82 时 del_fighter 已经把 fighter 从 _fighter_list 与场景中删除，
// 之后单发「4 加血」会落在不存在的对象上被静默丢弃（真机实证，详见
// flushTwinRevives 注释）。假死、护主复活都不能只发加血行，否则服务端认为怪还
// 活着、客户端已经看不到它 —— 玩家无处可打、checkVictory 又判定敌方存活，战斗
// 永远收不了场（卡怪）。
func (svc *XuanGuanService) xgRebuildEnemy(sess *session, tables *fightpkg.FightTables, id, hp int32) bool {
	if svc.Server == nil || sess == nil || sess.getBattle() == nil {
		return false
	}
	fs := sess.getBattle()
	e := fs.enemyByID(id)
	if e == nil || hp <= 0 {
		return false
	}
	if e.MaxHP <= 0 {
		return false
	}
	if hp > e.MaxHP {
		hp = e.MaxHP
	}
	force, order := int32(2), e.Order
	if f, o, ok := fs.Ctx.PositionOf(id); ok {
		force, order = f, o
	}
	// 先落库再下发：目标解析、受击、AI 都按服务端状态走。
	e.HP = hp
	e.MP = e.MaxMP
	svc.Fight().broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("62,%d,%s,%d,%d,%d,",
		id, e.Name, force, order, e.Shape), true))
	plan := &CastPlan{Tick: true, CasterID: id, SkillID: tickShellSkillID,
		Force: force, Order: order,
		Groups: []ActionGroup{
			{AddFighters: []FighterRow{{
				FighterID: id, Name: e.Name, Force: force, Order: order, ShapeID: e.Shape,
			}}},
			{Percents: []PercentRow{
				{Target: id, Prop: "iHpMax", Value: e.MaxHP},
				{Target: id, Prop: "iHp", Value: hp},
				{Target: id, Prop: "iHpPercent", Value: battlePct(hp, e.MaxHP)},
				{Target: id, Prop: "iMpMax", Value: e.MaxMP},
				{Target: id, Prop: "iMp", Value: e.MP},
				{Target: id, Prop: "iMpPercent", Value: 100},
			}},
		}}
	if !svc.Fight().castPlan(sess, plan, tables) {
		// 回滚：宁可判死（canFinish 随后放行收场），也不能留一只客户端看不见的活怪。
		e.HP = 0
		log.Printf("xuanguan_mech: 复活实体下发失败 id=%d，回滚为死亡", id)
		return false
	}
	log.Printf("xuanguan_mech: 复活实体重建 id=%d hp=%d/%d force=%d order=%d",
		id, hp, e.MaxHP, force, order)
	return true
}

// xgUnitSpeed 单位的战斗速度基数（iSpeed 属性）。玄关敌的 iSpeed 由 enemyAttrs
// 决定：默认取站位号，配置了 SpeedOverride 才用覆盖值；FightEnemy.Speed 只用于
// 召唤继承与面板展示，不是战斗速度。所以百分比速度加成必须取这里——直接取
// e.Order 会忽略 SpeedOverride，取 e.Speed 又会与真实速度脱钩。
func xgUnitSpeed(ctx *TurnCtx, e *FightEnemy) int32 {
	if e == nil {
		return 0
	}
	if ctx != nil {
		if v, ok := ctx.AttrOf(e.ID, "iSpeed"); ok && v > 0 {
			return int32(v)
		}
	}
	if e.SpeedOverride > 0 {
		return e.SpeedOverride
	}
	return e.Order
}

// xgPctBonus 百分比属性增量（v*pct/100，v>0 时至少 1；v<=0 返回 0）。
func xgPctBonus(v int32, pct int64) int32 {
	if v <= 0 || pct <= 0 {
		return 0
	}
	out := int32(int64(v) * pct / 100)
	if out < 1 {
		out = 1
	}
	return out
}

// canFinish 存在待复活/假死时阻止胜利结算（设计 §9 CanFinishFight）。
func (m *xuanGuanMechRuntime) canFinish(fs *BattleState) bool {
	if m == nil {
		return true
	}
	if m.feignPending > 0 {
		return false // 假死期间继续战斗，等补刀或复活
	}
	if m.guardianPending > 0 && m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID) {
		return false // Boss 待复活且命匣仍在
	}
	// 同生共死（twin）：只要还有登记在案的待复活单位，本回合不能收场——
	// 它们会在回合末由 flushTwinRevives 原位重建实体。
	if len(m.twinPending) > 0 {
		return false
	}
	return true
}

// notePlayerHarmfulSkill 记录玩家上一个有害技能（模仿机制，设计 §8.2 mimic）：
// 只记录伤害/控制类，下回合由模仿者在敌方行动时尝试复制。
func (m *xuanGuanMechRuntime) notePlayerHarmfulSkill(skillID string) {
	if m == nil || !m.has("mimic") || m.mimicID == 0 || skillID == "" {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		return
	}
	cat := enemySkillCategory(data, skillID)
	if cat != "damage" && cat != "control" {
		return
	}
	m.mimicQueued = skillID
}

// mimicCastPlan 模仿者复制玩家上一个有害技能（设计 §8.2 mimic）。返回 nil 表示
// 没有可复制技能、冷却中或目标不合法（本回合按普通 AI 行动）。
func (svc *XuanGuanService) mimicCastPlan(fs *BattleState, e *FightEnemy) *CastPlan {
	if fs == nil || fs.Ctx == nil || e == nil {
		return nil
	}
	m := fs.Ctx.Mech
	if m == nil || !m.has("mimic") || e.ID != m.mimicID || m.mimicCD > 0 || m.mimicReady == "" {
		return nil
	}
	sk := EnemySkill{ID: m.mimicReady}
	target, ok := svc.enemySkillTarget(fs, e, sk)
	if !ok {
		return nil
	}
	return svc.Fight().buildEnemySpellPlan(fs, e, target, sk)
}

// mechSummonMinion 召唤一只小怪（40 即时添加战士，复用分裂入场口径）：
// 血量按召唤者上限的 1/5、攻击减半，入场即参与存活判定与战斗。
func (svc *XuanGuanService) mechSummonMinion(fs *BattleState, sess *session, tables *fightpkg.FightTables,
	m *xuanGuanMechRuntime, summoner *FightEnemy) int32 {
	if fs == nil || sess == nil || summoner == nil {
		return 0
	}
	id := fs.nextSplitID()
	hp := summoner.MaxHP / 5
	if hp < 1 {
		hp = 1
	}
	order := int32(0)
	usedOrder := map[int32]bool{}
	for _, e := range fs.Enemies {
		if e != nil {
			usedOrder[e.Order] = true
		}
	}
	for _, cand := range []int32{12, 14, 13, 8, 18, 7} {
		if !usedOrder[cand] {
			order = cand
			break
		}
	}
	if order == 0 {
		order = 21
		for usedOrder[order] {
			order++
		}
	}
	// 外形按客户端名表取「傀儡娃娃」，与「献祭傀儡」名字一致（不沿用召唤者外形）。
	shape := int32(25002)
	if rules := LoadXuanGuanEnemyRules(); rules != nil {
		if id := xuanGuanMonsterShape("献祭傀儡", rules.MonsterAliases, nil, 0); id != 0 {
			shape = id
		}
	}
	ne := &FightEnemy{
		ID: id, Name: "献祭傀儡", Shape: shape,
		HP: hp, MaxHP: hp, Order: order,
		Attack: summoner.Attack / 2, Defence: summoner.Defence,
		Speed: summoner.Speed, Grade: summoner.Grade, Jingjie: summoner.Jingjie,
		Role: "damage",
	}
	fs.Enemies = append(fs.Enemies, ne)
	fs.Ctx.RegisterAt(id, UnitEnemy, 2, order)
	rows := []FighterRow{{FighterID: id, Name: ne.Name, Force: 2, Order: order, ShapeID: ne.Shape}}
	attrs := []PercentRow{
		{Target: id, Prop: "iHpMax", Value: hp},
		{Target: id, Prop: "iHp", Value: hp},
		{Target: id, Prop: "iHpPercent", Value: 100},
	}
	plan := &CastPlan{Tick: true, CasterID: summoner.ID, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{AddFighters: rows}, {Percents: attrs}}}
	if !svc.Fight().castPlan(sess, plan, tables) {
		// 回滚：40 没发出去，客户端没有这只召唤物，服务端却留着它参与存活判定
		// → 玩家打不到、收场判定又认为敌人还活着（卡怪）。宁可当它没召出来。
		ne.HP = 0
		kept := fs.Enemies[:0]
		for _, e := range fs.Enemies {
			if e != nil && e.ID != id {
				kept = append(kept, e)
			}
		}
		fs.Enemies = kept
		log.Printf("fight: 召唤物入场组流失败 summoner=%d id=%d，已回滚", summoner.ID, id)
		return 0
	}
	log.Printf("fight: 召唤献祭：%s 召出 %s(id=%d)", summoner.Name, ne.Name, id)
	return id
}

// transformSkill 阶段变身换技能组（设计 §8.3 transform）：从本层段技能池补 1 个
// 未拥有的高伤害技能。数据不可用时静默跳过，仅保留加速/护盾/改名表现。
func (m *xuanGuanMechRuntime) transformSkill(fs *BattleState, e *FightEnemy) {
	rules := LoadXuanGuanEnemyRules()
	data, err := skillpkg.LoadSkillData()
	if rules == nil || err != nil || data == nil || e == nil {
		return
	}
	seg := rules.segmentFor(m.level)
	if seg == nil {
		return
	}
	var pool []string
	if e.Faction != "" {
		for _, sch := range rules.Schools {
			if sch.Name == e.Faction {
				pool = humanEnemySkillPool(data, sch.ID, uint32(e.Grade))
				break
			}
		}
	} else if e.Race != "" {
		pool = SummonRaceSkillIDs(e.Race, uint32(seg.Jingjie))
	}
	if len(pool) == 0 {
		return
	}
	rng := rand.New(rand.NewSource(int64(m.level)*104729 + 5))
	for _, sk := range buildEnemySkills(data, pool, "damage", false, rng, e.Grade) {
		if sk.Category != "damage" || fs.enemySkillByID(e, sk.ID) != nil {
			continue
		}
		e.Skills = append(e.Skills, sk)
		return
	}
}
