package fs2server

// fightflow_attrs.go —— 单位查询/属性/技能列表（由 fightflow.go 拆分，仅文件组织调整，语义不变）。

import (
	fightpkg "fs2server/internal/fight"
	"log"
	"math"
	"strconv"
	"strings"
)

// mustKillEnemies 返回「必须击杀」的敌方单位（非保护、非服输、非无敌）。
// 服输型主怪（白眼娘/监斩官，官方 2011-05 玩法口径）不要求击杀：其余敌方
// 全灭后它自己 83 逃跑，战斗判胜。无敌单位（白眼娘）同理打不死，不计入。
func (fs *BattleState) mustKillEnemies() []*FightEnemy {
	if fs.WinMode == "boss" {
		out := []*FightEnemy{}
		for _, e := range fs.Enemies {
			if e == nil || e.Protected || e.Surrender || e.Invincible {
				continue
			}
			if e.IsBoss {
				out = append(out, e)
			}
		}
		return out
	}
	out := []*FightEnemy{}
	for _, e := range fs.Enemies {
		if !e.Protected && !e.Surrender && !e.Invincible {
			out = append(out, e)
		}
	}
	return out
}

// aliveMustKillEnemies 数「必须击杀」的存活敌方。
func (fs *BattleState) aliveMustKillEnemies() int {
	n := 0
	for _, e := range fs.mustKillEnemies() {
		if e.HP > 0 {
			n++
		}
	}
	return n
}

// aliveSurrenderEnemy 取存活中的服输型主怪（至多一只；无则 nil）。
func (fs *BattleState) aliveSurrenderEnemy() *FightEnemy {
	for _, e := range fs.Enemies {
		if e.Surrender && e.HP > 0 {
			return e
		}
	}
	return nil
}

// enemyAttrsFor 在敌方基础属性上叠加存活器魂对 BOSS 的增益（atk/def/speed）。
func (fs *BattleState) enemyAttrsFor(e *FightEnemy) map[string]uint64 {
	m := enemyAttrs(e)
	if fs == nil || e == nil || !e.IsBoss {
		return m
	}
	atk, def, spd := fs.EnrageAtk, fs.EnrageDef, fs.EnrageSpeed
	// 魂能（临潼关噬魂魔）：每层魂能让 BOSS 攻击 +AtkPerStack，等价于「魂越多，
	// 灵魂冲击越疼」。放在这里而不是改技能公式，是为了不动既有技能结算路径。
	if e.Soul != nil && fs.SoulEnergy > 0 {
		atk += e.Soul.AtkPerStack * float64(fs.SoulEnergy)
	}
	for _, a := range fs.Enemies {
		if a == nil || a.HP <= 0 || a.AuraStat == "" {
			continue
		}
		switch a.AuraStat {
		case "atk":
			atk += a.AuraValue
		case "def":
			def += a.AuraValue
		case "speed":
			spd += a.AuraValue
		}
	}
	if atk > 0 {
		base := int64(m["iAttack"])
		if base == 0 {
			base = int64(fightEnemyATK)
		}
		m["iAttack"] = uint64(float64(base) * (1 + atk))
	}
	if def > 0 {
		base := int64(m["iDefence"])
		if base == 0 {
			// 敌方没有防御基值时，用普攻基准作为兜底，保证器魂的防御加成
			// 在 AttrOf（伤害减伤实际读的路径）上真实生效。
			base = int64(fightEnemyATK)
		}
		m["iDefence"] = uint64(float64(base) * (1 + def))
	}
	if spd > 0 {
		base := int64(m["iSpeed"])
		if base == 0 {
			base = int64(e.Order)
		}
		m["iSpeed"] = uint64(float64(base) * (1 + spd))
	}
	return m
}

// settleShajieMechanics 结算杀劫专属回合末机制（梦境朝歌，用户 2026-12-14 定稿）：
//   - 心防流失（protect_drain）：BOSS 存活且本回合没被控制 → 保护单位掉血；
//   - 吞噬（devour）：BOSS 每 N 回合吞掉一名指定己方单位，回血 + 加攻。
//
// 两个机制的共同点是「改动的是 BOSS 与它自己人」，与器魂回血同一时点（回合末、
// 下一回合帧之前），所以血条变化与 applyAuraTick 一样用 15 属性组流下发，
// 玩家不用等到下一次受伤才看到心防掉到 0。
//
// 全部是 opt-in：编成里没配这两个字段时直接返回，普通遇敌与既有杀劫战零影响。
func (svc *FightService) settleShajieMechanics(fs *BattleState, sess *session, tables *fightpkg.FightTables) {
	if svc.Server == nil || fs == nil || sess == nil {
		return
	}
	res := fs.applyShajieMechanics()
	if !res.DrainHit && !res.DevourHit && !res.LtgHit {
		return
	}
	if len(res.Rows) == 0 || tables == nil || res.BossID == 0 {
		return
	}
	plan := &CastPlan{Tick: true, CasterID: res.BossID, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{Percents: res.Rows}}}
	svc.castPlan(sess, plan, tables)
}

// shajieMechTickResult 是一次回合末机制的产物：下发给客户端的血条行 + 命中标记。
type shajieMechTickResult struct {
	Rows      []PercentRow
	BossID    int32
	DrainHit  bool
	DevourHit bool
	LtgHit    bool
}

// applyShajieMechanics 只改状态并收集血条行，不碰网络（单测可直接构造 BattleState 调用）。
func (fs *BattleState) applyShajieMechanics() shajieMechTickResult {
	res := shajieMechTickResult{}
	if fs == nil {
		return res
	}
	rows := make([]PercentRow, 0, 8)
	pushHP := func(e *FightEnemy) {
		pct := int32(0)
		if e.MaxHP > 0 {
			pct = int32(int64(e.HP) * 100 / int64(e.MaxHP))
		}
		rows = append(rows, PercentRow{Target: e.ID, Prop: "iHp", Value: e.HP},
			PercentRow{Target: e.ID, Prop: "iHpPercent", Value: pct})
	}
	// —— 心防流失 ——
	// 被控（眩晕/昏睡等带 noact 的控制）时「无法维持心防压迫」：这一回合不流失，
	// 这就是玩家打断 BOSS 的收益（原服「打断持续加血」的等价设计）。
	for _, boss := range fs.Enemies {
		if boss == nil || boss.HP <= 0 || boss.ProtectDrain <= 0 {
			continue
		}
		if fs.Ctx.HasFlag(boss.ID, FlagNoAct) {
			continue
		}
		for _, p := range fs.Enemies {
			if p == nil || !p.Protected || p.HP <= 0 {
				continue
			}
			if boss.ProtectDrainUnit != "" && p.Name != boss.ProtectDrainUnit {
				continue
			}
			p.HP -= boss.ProtectDrain
			if p.HP <= 0 {
				p.HP = 0
				if p.DeathTurn == 0 {
					p.DeathTurn = fs.Turn.Load()
				}
			}
			pushHP(p)
			res.DrainHit = true
		}
	}
	// —— 吞噬 ——
	// 回合号取整倍数触发（第 3/6/9 回合…）。找不到目标就不吞（不补刀到玩家身上）。
	turn := fs.Turn.Load()
	for _, boss := range fs.Enemies {
		if boss == nil || boss.HP <= 0 || boss.Devour == nil || boss.Devour.EveryTurns <= 0 {
			continue
		}
		if turn <= 0 || turn%boss.Devour.EveryTurns != 0 {
			continue
		}
		for _, victim := range fs.Enemies {
			if victim == nil || victim == boss || victim.HP <= 0 {
				continue
			}
			if boss.Devour.Target != "" && victim.Name != boss.Devour.Target {
				continue
			}
			victim.HP = 0
			if victim.DeathTurn == 0 {
				victim.DeathTurn = turn
			}
			if boss.Devour.HealPct > 0 && boss.MaxHP > 0 {
				boss.HP += int32(float64(boss.MaxHP) * boss.Devour.HealPct)
				if boss.HP > boss.MaxHP {
					boss.HP = boss.MaxHP
				}
			}
			if boss.Devour.AtkPct > 0 {
				boss.Attack = int32(float64(boss.Attack) * (1 + boss.Devour.AtkPct))
			}
			pushHP(victim)
			pushHP(boss)
			fs.DevourCount++
			res.DevourHit = true
			break // 每回合只吞一只
		}
	}
	// —— 临潼关：魂能累积 / 众魂宴 / 复生 + 雷箭 / BOSS 逃跑 ——
	if ltg := fs.applyLtgMechanics(&rows); ltg.Hit {
		res.LtgHit = true
	}
	if res.DrainHit {
		fs.DrainTicks++
	}
	res.Rows = rows
	for _, e := range fs.Enemies {
		if e == nil || e.HP <= 0 {
			continue
		}
		if e.ProtectDrain > 0 || e.Devour != nil || e.Soul != nil {
			res.BossID = e.ID
			break
		}
	}
	return res
}

// applyAuraTick 每回合开始的器魂回血 / 哪吒助战结算，并把 BOSS 血条变化用
// 完整 15 属性组流下发（客户端血条不需要等玩家下次伤害才刷新）。
func (svc *FightService) applyAuraTick(fs *BattleState, sess *session) {
	if svc.Server == nil || fs == nil || sess == nil {
		return
	}
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		log.Printf("fight: 器魂血条组流加载战斗表失败: %v", err)
		return
	}
	heal := 0.0
	for _, a := range fs.Enemies {
		if a != nil && a.HP > 0 && a.AuraStat == "heal" {
			heal += a.AuraValue
		}
	}
	if heal <= 0 && fs.AllyDamage <= 0 {
		return
	}
	rows := make([]PercentRow, 0, 4)
	bossID := int32(0)
	for _, e := range fs.Enemies {
		if e == nil || !e.IsBoss || e.HP <= 0 {
			continue
		}
		bossID = e.ID
		old := e.HP
		if heal > 0 {
			e.HP += int32(heal)
			if e.HP > e.MaxHP {
				e.HP = e.MaxHP
			}
		}
		if fs.AllyDamage > 0 {
			e.HP -= fs.AllyDamage
			if e.HP <= 0 {
				e.HP = 0
				e.DeathTurn = fs.Turn.Load()
			}
		}
		if e.HP != old {
			pct := int32(0)
			if e.MaxHP > 0 {
				pct = int32(int64(e.HP) * 100 / int64(e.MaxHP))
			}
			rows = append(rows,
				PercentRow{Target: e.ID, Prop: "iHp", Value: e.HP},
				PercentRow{Target: e.ID, Prop: "iHpPercent", Value: pct},
			)
		}
	}
	if len(rows) == 0 || bossID == 0 {
		return
	}
	plan := &CastPlan{Tick: true, CasterID: bossID, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{Percents: rows}}}
	svc.castPlan(sess, plan, tables)
}

// enemyAttrs 敌方单位的可查属性。敌方无独立属性表（设计 §3.3，敌方伤害固定值），
// 唯一可用的是站位号 Order —— StartFight 的 slots 表 {13,8,18,12,14,7} 是**非顺序
// 分布**，即设计者给敌方单位的排序键。把 Order 当 iSpeed 供 `sort by speed` 使用，
// 否则全部 key=0 并列、按站位号升序兜底（fighttargets.go:525），风寒/星落的
// 「敌方速度最高 4」会退化成「站位号最小 4」，与 desc 相反。
func enemyAttrs(e *FightEnemy) map[string]uint64 {
	spd := uint64(e.Order)
	if e.SpeedOverride > 0 {
		spd = uint64(e.SpeedOverride)
	}
	m := map[string]uint64{"iSpeed": spd}
	// 玄关职业化快照（零值不注入，旧敌人仍只有 iSpeed——保持既有测试/语义）。
	if e.Attack > 0 {
		m["iAttack"] = uint64(e.Attack)
	}
	if e.Defence > 0 {
		m["iDefence"] = uint64(e.Defence)
	}
	if e.Mingzhong > 0 {
		m["iMingzhong"] = uint64(e.Mingzhong)
	}
	if e.Chuantou > 0 {
		m["iFashuChuantou"] = uint64(e.Chuantou)
	}
	if e.Grade > 0 {
		m["iGrade"] = uint64(e.Grade)
	}
	if e.Jingjie > 0 {
		m["iJingjie"] = uint64(e.Jingjie)
	}
	for k, v := range e.Qiang {
		if v > 0 {
			m[k] = uint64(v)
		}
	}
	for k, v := range e.Kangxing {
		if v > 0 {
			m[k] = uint64(v)
		}
	}
	// 暴击等级取战斗规则表配置（crit.enemyLevel，0 = 敌人不暴击）。
	if cfg := CombatRulesTable(); cfg != nil && cfg.Crit.EnemyLevel > 0 {
		m["iWuliBaojiji"] = cfg.Crit.EnemyLevel
		m["iFashuBaoji"] = cfg.Crit.EnemyLevel
		m["iWuliBaoji"] = 0
		m["iWuliBaojidu"] = 0
		m["iFashuBaojidu"] = 0
	}
	return m
}

// enemySkillScope 敌方法术公式作用域（设计 §4.5）：以 enemyAttrs 为底，经
// BattleState.Attrs 叠加状态属性层与机制加成，补齐技能公式可能引用的血量/
// 防御/抗性/暴击等面板键。旧敌人零值快照沿用 fightEnemyATK / grade=60，
// 行为不变；技能与普攻从此共用同一套面板口径（普攻已在 enemyTurn 手动叠加
// StateAttrMods）。iHpMax/iHp 此前缺失，引用它们的技能公式取 0。
func enemySkillScope(fs *BattleState, e *FightEnemy) map[string]uint64 {
	scope := map[string]uint64{}
	if e == nil {
		return scope
	}
	if fs != nil {
		if attrs, ok := fs.Attrs(e.ID); ok {
			for k, v := range attrs {
				scope[k] = v
			}
		}
	}
	if len(scope) == 0 {
		for k, v := range enemyAttrs(e) {
			scope[k] = v
		}
	}
	atk := e.Attack
	if atk <= 0 {
		atk = fightEnemyATK
	}
	if _, ok := scope["iAttack"]; !ok {
		scope["iAttack"] = uint64(atk)
	}
	power := uint64(atk * 2)
	if _, ok := scope["iFashu"]; !ok {
		scope["iFashu"] = power
	}
	// 低段强法曲线从 0 起步：缺键回退 attack*2，避免法术打出 0 伤害。
	for _, k := range []string{"iQianghuo", "iQiangshui", "iQiangfeng", "iQiangdi"} {
		if _, ok := scope[k]; !ok {
			scope[k] = power
		}
	}
	if _, ok := scope["iGrade"]; !ok {
		scope["iGrade"] = 60
	}
	if _, ok := scope["iJingjie"]; !ok {
		scope["iJingjie"] = 60
	}
	if e.MaxHP > 0 {
		scope["iHpMax"] = uint64(e.MaxHP)
	}
	if e.HP > 0 {
		scope["iHp"] = uint64(e.HP)
	} else {
		scope["iHp"] = 0
	}
	return scope
}

// Attr 实现 UnitStateSource：玩家查 PlayerState.Attrs（实时引用）；灵兽查实例
// 五维/五行映射；法宝查 Props 映射；敌方查 enemyAttrs（仅 iSpeed，见其注释）。
// 状态属性层（风怒 iQiangfeng 增量等，设计块 G 第 3 点）统一在 baseAttr 之上叠加。
func (fs *BattleState) Attr(fighterID int32, key string) (uint64, bool) {
	v, ok := fs.baseAttr(fighterID, key)
	if ok {
		v = fs.applyStateAttr(fighterID, key, v)
	}
	// 组队阵法：阵眼属性可以在单位自身没有该键时引入（例如宠物原本没有
	// 物理免疫等级），所以缺失分支也要查一次，查到了就把 ok 置真。
	if b, has := fs.lineupBonus(fighterID, key); has {
		v += b
		ok = true
	}
	if !ok {
		return 0, false
	}
	return v, true
}

// baseAttr 单位自身属性源（不含状态层叠加）：玩家实时属性表 / 灵兽实例映射
// （含 stat_mod 叠加）/ 法宝 Props / 敌方站位号。
func (fs *BattleState) baseAttr(fighterID int32, key string) (uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		v, ok := summonAttrs(s)[key]
		if ok {
			v = fs.applyAttrMod(fighterID, key, v)
		}
		return v, ok
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		v, ok := fabaoAttrs(f)[key]
		return v, ok
	}
	if e := fs.enemyByID(fighterID); e != nil {
		v, ok := fs.enemyAttrsFor(e)[key]
		return v, ok
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil || p.St.Attrs == nil {
		return 0, false
	}
	v, ok := p.St.Attrs[key]
	// 装备暴击类属性（等级/程度/抗暴击）：开战时快照在 FightPlayer 上，
	// 与基础属性相加；存档 st.Attrs 不写入，避免战斗结束污染角色面板。
	if b := p.BattleCritAttrs[key]; b > 0 {
		if ok {
			v += b
		} else {
			v, ok = b, true
		}
	}
	return v, ok
}

// applyStateAttr 把状态携带的属性增量叠加到基础值（activeState.Attrs 同键累加，
// 见 TurnCtx.StateAttrMods）：风怒用 value_formula 写 iQiangfeng，此前只挂在
// 状态表上、公式 scope 取不到（设计块 G"属性生效点缺"）。增量可负（降攻类
// debuff），钳 0 下限与 applyAttrMod 同口径。
func (fs *BattleState) applyStateAttr(fighterID int32, key string, v uint64) uint64 {
	if fs.Ctx == nil {
		return v
	}
	mods := fs.Ctx.StateAttrMods(fighterID)
	if len(mods) == 0 {
		return v
	}
	d, ok := mods[key]
	if !ok || d == 0 {
		return v
	}
	nv := int64(v) + d
	if nv < 0 {
		nv = 0
	}
	return uint64(nv)
}

// GearHPMaxBonus 装备 + 心法的气血上限加成（C-8 口径 A：战斗上限与面板一致）。
// 只作为 unitMaxHP 的 mods 层使用，绝不并入 FightPlayer.MaxHP。
func GearHPMaxBonus(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	var sum int64
	if b := EquipAttrBonus(st); b != nil {
		sum += b["iHpMax"]
	}
	if b := XinfaAttrBonus(st.Xinfa.Levels); b != nil {
		sum += b["iHpMax"]
	}
	return clampInt32(sum)
}

// GearMPMaxBonus 装备 + 心法的法力上限加成（与 GearHPMaxBonus 同构）。
func GearMPMaxBonus(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	var sum int64
	if b := EquipAttrBonus(st); b != nil {
		sum += b["iMpMax"]
	}
	if b := XinfaAttrBonus(st.Xinfa.Levels); b != nil {
		sum += b["iMpMax"]
	}
	return clampInt32(sum)
}

func clampInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// battlePct 是「当前值 / 上限」百分比的**唯一口径**：四舍五入到整数百分比，并钳到 0..100。
//
// 两条硬性约定：
//  1. 中间量用 int64 —— `hp * 100` 在 hp > 21,474,836 时会溢出 int32，
//     溢出后的负数会被下游 `if pct < 0 { pct = 0 }` 钳成 0（满血血条直接空）。
//  2. 同一血量在开战 15 帧 / 伤害帧 / 回蓝帧 / 换宠帧必须算出**同一个**百分比，
//     否则头顶血条会在帧之间跳动。所有下发 iHpPercent / iMpPercent 的地方
//     都必须走它，禁止再写第二套公式（历史问题 N-1 / N-5）。
func battlePct(cur, max int32) int32 {
	if max <= 0 {
		return 0
	}
	if cur < 0 {
		cur = 0
	}
	if cur > max {
		cur = max
	}
	return int32((int64(cur)*100 + int64(max)/2) / int64(max))
}

// unitMaxHP 是战斗内"某单位血上限"的唯一入口：按单位类型取 base，
// 再叠加状态层与灵兽 stat_mod 的 iHpMax；玩家额外叠加装备/心法（口径 A）。
// HPInfo、applyPlan、开战 15 帧、玄关百分比都只调它，禁止再写第二套公式。
func (fs *BattleState) unitMaxHP(fid int32) (int32, bool) {
	if fs == nil {
		return 0, false
	}
	if s := fs.summonByID(fid); s != nil {
		return fs.hpMaxWithMods(fid, int32(s.MaxHP)), true
	}
	if fs.fabaoByID(fid) != nil {
		return fightFabaoHP, true
	}
	if p := fs.playerOfFID(fid); p != nil {
		base := clampInt32(int64(p.MaxHP) + int64(p.GearHPMax))
		return fs.hpMaxWithMods(fid, base), true
	}
	for _, e := range fs.Enemies {
		if e.ID == fid {
			// 敌方与玩家/灵兽同口径：状态层 iHpMax 也要进入上限，
			// 否则公式 scope 已叠加、HPInfo/15 行却没叠加（H-10）。
			return fs.hpMaxWithMods(fid, e.MaxHP), true
		}
	}
	return 0, false
}

// unitMaxMP 是战斗内"某单位法力上限"的唯一入口（与 unitMaxHP 同构）。
func (fs *BattleState) unitMaxMP(fid int32) (int32, bool) {
	if fs == nil {
		return 0, false
	}
	if s := fs.summonByID(fid); s != nil {
		return fs.mpMaxWithMods(fid, int32(s.MaxMP)), true
	}
	if fs.fabaoByID(fid) != nil {
		return 0, true
	}
	if p := fs.playerOfFID(fid); p != nil {
		base := clampInt32(int64(p.MaxMP) + int64(p.GearMPMax))
		return fs.mpMaxWithMods(fid, base), true
	}
	for _, e := range fs.Enemies {
		if e.ID == fid {
			return fs.mpMaxWithMods(fid, e.MaxMP), true
		}
	}
	return 0, false
}

// HPInfo 实现 UnitStateSource：玩家在 PlayerHP/PlayerMax，灵兽在 SummonInstance，
// 法宝在固定 1/1（无血量字段），敌方在 Enemies。血量由结算引擎就地维护
// （fightturn.go applyPlan 直改字段），源只读不做快照，保证 handler 结算前
// 看到的始终是实时值。
func (fs *BattleState) HPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		mx, _ := fs.unitMaxHP(fighterID)
		return int32(s.HP), mx, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		_ = f
		return fightFabaoHP, fightFabaoHP, true
	}
	if p := fs.playerOfFID(fighterID); p != nil {
		mx, _ := fs.unitMaxHP(fighterID)
		return p.HP, mx, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.HP, e.MaxHP, true
		}
	}
	return 0, 0, false
}

// hpMaxWithMods 血量上限 + 状态层 iHpMax 增量（一夫当关 / 狂血 / 热血沸腾 /
// 固脉：desc「提高气血上限」「提高气血上限并回复」的**实际生效点**）。
//
// 背景（133 保真 E-F）：StateAttrMods 只把 iHpMax 叠加进公式属性 scope
// （fightplan.go StateAttrMods / fightflow 属性层），HPInfo 的 max 一直是字段原值
// → 上限只有 15 行显示、不参与血条百分比/回血钳制/承伤判定。
// 本函数让状态携带的 iHpMax 进入 HPInfo：状态到期即消失（自动恢复），
// 战斗收场写回存档仍用 PlayerMax 原值（fightflow.go 收场段），不污染角色面板。
func (fs *BattleState) hpMaxWithMods(fid int32, base int32) int32 {
	if fs.Ctx == nil {
		return base
	}
	d := fs.Ctx.StateAttrMods(fid)["iHpMax"] // nil map 读取返回 0
	// 灵兽 stat_mod 的 iHpMax（神兽 910 圣血「气血总共提升32106」）同样进入
	// 实际血上限——否则该被动只有属性面板值、不参与血条/承伤判定。
	if m := fs.SummonAttrMods[fid]; m != nil {
		d += m["iHpMax"]
	}
	if d == 0 {
		return base
	}
	n := int64(base) + d
	if n < 0 {
		n = 0
	}
	return clampInt32(n)
}

// mpMaxWithMods 法力上限 + 状态层/灵兽 stat_mod 的 iMpMax 增量（与 hpMaxWithMods 同构）。
func (fs *BattleState) mpMaxWithMods(fid int32, base int32) int32 {
	if fs.Ctx == nil {
		return base
	}
	d := fs.Ctx.StateAttrMods(fid)["iMpMax"]
	if m := fs.SummonAttrMods[fid]; m != nil {
		d += m["iMpMax"]
	}
	if d == 0 {
		return base
	}
	n := int64(base) + d
	if n < 0 {
		n = 0
	}
	return clampInt32(n)
}

// MPInfo 实现 UnitStateSource（T3.3）：玩家在 PlayerMP/PlayerMaxMP，灵兽在
// SummonInstance，法宝无法力概念（0/0，零耗蓝技能不查此源），敌方在 Enemies
// （StartFight 下发 15 时同一来源）。
func (fs *BattleState) MPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		mx, _ := fs.unitMaxMP(fighterID)
		return int32(s.MP), mx, true
	}
	if fs.fabaoByID(fighterID) != nil {
		return 0, 0, true
	}
	if p := fs.playerOfFID(fighterID); p != nil {
		mx, _ := fs.unitMaxMP(fighterID)
		return p.MP, mx, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.MP, e.MaxMP, true
		}
	}
	return 0, 0, false
}

// Attrs 实现 UnitStateSource（T3.3 + §5.5）：玩家整套属性表（实时引用），
// 灵兽/法宝按实例字段映射，公式求值 scope 需全量注入；敌方取 enemyAttrs
// （仅 iSpeed=站位号，敌方无独立属性表，设计 §3.3）。
// 状态属性层与 Attr 同口径叠加：有增量时返回**拷贝**（PlayerAttrs 是存档实时
// 引用，绝不能把风怒的 iQiangfeng 增量写回存档——战斗结束会永久涨属性）。
func (fs *BattleState) Attrs(fighterID int32) (map[string]uint64, bool) {
	base, ok := fs.baseAttrs(fighterID)
	if !ok {
		return nil, false
	}
	var mods map[string]int64
	if fs.Ctx != nil {
		mods = fs.Ctx.StateAttrMods(fighterID)
	}
	lineup := fs.lineupBonusMap(fighterID)
	if len(mods) == 0 && len(lineup) == 0 {
		return base, true
	}
	out := make(map[string]uint64, len(base)+len(mods)+len(lineup))
	for k, v := range base {
		out[k] = v
	}
	for k, d := range mods {
		nv := int64(out[k]) + d
		if nv < 0 {
			nv = 0
		}
		out[k] = uint64(nv)
	}
	// 阵法层最后叠加：baseAttrs 对英雄可能直接返回 p.St.Attrs 引用，
	// 这里先整表拷贝再写，绝不回写存档属性表。
	for k, b := range lineup {
		out[k] += b
	}
	return out, true
}

// baseAttrs 单位自身属性表（不含状态层叠加）。
func (fs *BattleState) baseAttrs(fighterID int32) (map[string]uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		attrs := summonAttrs(s)
		for k := range attrs {
			attrs[k] = fs.applyAttrMod(fighterID, k, attrs[k])
		}
		return attrs, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoAttrs(f), true
	}
	if e := fs.enemyByID(fighterID); e != nil {
		return fs.enemyAttrsFor(e), true
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil || p.St.Attrs == nil {
		return nil, false
	}
	if len(p.BattleCritAttrs) == 0 {
		return p.St.Attrs, true
	}
	out := make(map[string]uint64, len(p.St.Attrs)+len(p.BattleCritAttrs))
	for k, v := range p.St.Attrs {
		out[k] = v
	}
	for k, v := range p.BattleCritAttrs {
		out[k] += v
	}
	return out, true
}

// SkillList 实现 UnitStateSource（T3.3 + §5.5）：玩家技能表（PlayerState.Skills
// 实时引用，与 67 下发同一集合）；灵兽用 SummonInstance.Skills（字符串转 uint32，
// 非数字跳过）；法宝用 info_fabao_config 的 skill1..4（fabaoSkillIDs）；敌方无技能表。
// 技能公式仍从 skills_data.json 同一张表取（按 Kind 区分），不另建技能目录。
func (fs *BattleState) SkillList(fighterID int32) ([]uint32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		ids := make([]uint32, 0, len(s.Skills)+2)
		seen := map[uint32]bool{}
		for _, raw := range s.Skills {
			v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
			if err != nil || v == 0 || seen[uint32(v)] {
				continue
			}
			seen[uint32(v)] = true
			ids = append(ids, uint32(v))
		}
		// 天生技不占孔位，但主动版（神兽 9501/9201/9301/9401/9601）必须能施放：
		// 325 施法校验按本表判定，不并进来客户端点了也放不出。被动版不进表
		// （放了也没有伤害段，只会白耗蓝）。
		passive := summonSkillPassiveMap()
		for _, full := range SummonBirthSkills(s) {
			if passive[baseOfSkillID(full)] {
				continue
			}
			v, err := strconv.ParseUint(strings.TrimSpace(full), 10, 32)
			if err != nil || v == 0 || seen[uint32(v)] {
				continue
			}
			seen[uint32(v)] = true
			ids = append(ids, uint32(v))
		}
		return ids, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoSkillIDs(f.TypeID), true
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil {
		return nil, false
	}
	return p.St.Skills, true
}

// departPrefixOf 当前装备系（depart）对应的 3 位技能前缀；未配置返回空（不过滤）。
func departPrefixOf(st *PlayerState) string {
	g, ok := departGroup[st.School]
	if !ok {
		return ""
	}
	dep := st.Depart
	if dep == 0 {
		dep = departDefault
	}
	return g[dep]
}

// skillsForDepart 只保留当前系技能（被动/触发登记用）。真机 2026-12-03：
// 3 系被动串触发（风火/天命角色也吃到金光神盾/幸运）——技能表存的是全系已学
// 技能，但只有当前装备系的被动/触发应当生效。
func skillsForDepart(st *PlayerState) []uint32 {
	prefix := departPrefixOf(st)
	if prefix == "" || len(st.Skills) == 0 {
		return st.Skills
	}
	out := make([]uint32, 0, len(st.Skills))
	for _, sid := range st.Skills {
		if skillDepartPrefix(sid) == prefix {
			out = append(out, sid)
		}
	}
	return out
}
