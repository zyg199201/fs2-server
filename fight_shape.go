package fs2server

import "log"

// fight_shape.go —— 战斗内「变身」技能的外形切换（80 命令）。
//
// 协议链路（已对客户端逐环核实）：
//
//	服务端 CastPlan.Groups[i].Shapes = [{Target, ResID}]
//	  → fightbuilder.WireBuilder.ChangeShape(target, resID)
//	  → 动作组里写一条 "变身" 命令：[80][target_id][res_id]
//	  → 客户端 fight_protocol.lua.dec:552 存入 cur_action.change_shape_list
//	  → do_skill.lua.dec:701  target.set_resid(target, shape_info.res_id)
//
// 客户端**没有任何本地映射**：变身成什么外形完全由服务端下发的 res_id 决定。
// 早先服务端只有「杀劫副本刽子手」按血量阈值变身（FightEnemy.TransformResID），
// 玩家放「南斗星官」「圣巫」这类技能时完全不下发 80，所以形象不变。
//
// 本次接入（用户决策 2026-12-07）：
//   - 圣巫 → res_id 10008（客户端 info_enemy_picture 里「圣巫」的形象）
//   - 南斗星官 → 暂沿用 10008
//   - 变身持续到状态回合结束；回合到期还原、战斗结束还原。

// resIDSource 是 UnitStateSource 的**可选**扩展：能报单位原始外形的实现才满足。
// 用类型断言而不是直接加进接口，避免给每个测试桩都加一个用不到的方法。
type resIDSource interface {
	Resid(fighterID int32) int32
}

// summonShapeResID 是「状态名 → 变身后的外形 res_id」映射。
//
// 只登记**确定要变身**的状态。键与 skills_data.json 的 effect.buff.state、
// fight_status 的名字一致（中文名）。
var summonShapeResID = map[string]int32{
	"圣巫":   10008,
	"南斗星官": 10008, // 用户决策：暂无专属形象，先沿用圣巫的 10008
}

// shapeResIDForState 返回某状态是否对应变身；isShape=false 表示不是变身状态。
func shapeResIDForState(state string) (resID int32, isShape bool) {
	if state == "" {
		return 0, false
	}
	r, ok := summonShapeResID[state]
	if !ok || r <= 0 {
		return 0, false
	}
	return r, true
}

// applyShapeChange 在当前动作组里追加一条 80 变身，并在战斗状态里登记
// 「该 fighter 当前处于变身」，供回合到期 / 战斗结束时还原。
//
// 必须在 engine 的动作组上下文里调用（e.g 是当前组）。
func (e *engine) applyShapeChange(target int32, state string) {
	if e == nil || e.g == nil || e.ctx == nil {
		return
	}
	resID, ok := shapeResIDForState(state)
	if !ok {
		return
	}
	// 同一组内重复挂同一变身只发一条（与 applyState 的合并口径一致）。
	for _, s := range e.g.Shapes {
		if s.Target == target && s.ResID == resID {
			return
		}
	}
	// 变身前的原始外形：必须在**这一刻**冻结（客户端 set_resid 之后就查不到了）。
	// 用可选接口取，不塞进 UnitStateSource —— 否则所有测试桩都要跟着加方法。
	var orig int32
	if rs, ok := e.ctx.src.(resIDSource); ok && rs != nil {
		orig = rs.Resid(target)
	}
	e.g.Shapes = append(e.g.Shapes, ShapeRow{Target: target, ResID: resID})
	e.ctx.SetShape(target, resID, orig)
	log.Printf("fight: 变身 target=%d state=%s res_id=%d", target, state, resID)
}

// fightShapes 记录本场战斗中每个 fighter 的变身状态。
//
// 放在 TurnCtx 上而不是 BattleState：它与 Flags/Linger 同层，都随「本场战斗」
// 生命周期存在，回合引擎是唯一写者。
type fightShape struct {
	ResID     int32  // 变身后的 res_id
	OrigResID int32  // 变身前的 res_id（还原用；登记时一并冻结）
	State     string // 触发变身的状态名（到期靠它匹配）
}

// SetShape 登记 fighter 处于变身态（幂等：已变身则不覆盖）。
//
// orig 是变身前的 res_id —— **必须在变身当下冻结**。客户端 set_resid 之后，
// 服务端这边再想反查"原来长什么样"就需要额外接口；而 TurnCtx 的
// UnitStateSource 并不暴露 resid，所以登记时一并存下来最省事也最可靠。
func (c *TurnCtx) SetShape(target int32, resID, orig int32) {
	if c == nil || target == 0 || resID <= 0 {
		return
	}
	if c.shapes == nil {
		c.shapes = map[int32]fightShape{}
	}
	if _, ok := c.shapes[target]; ok {
		return
	}
	c.shapes[target] = fightShape{ResID: resID, OrigResID: orig}
}

// ShapeOf 返回 fighter 当前的变身 res_id（0 = 未变身）。
func (c *TurnCtx) ShapeOf(target int32) int32 {
	if c == nil || c.shapes == nil {
		return 0
	}
	return c.shapes[target].ResID
}

// ClearShape 取消登记并返回该 fighter 的变身登记（ok=false = 本来就没变身）。
func (c *TurnCtx) ClearShape(target int32) (fightShape, bool) {
	if c == nil || c.shapes == nil {
		return fightShape{}, false
	}
	s, ok := c.shapes[target]
	if !ok {
		return fightShape{}, false
	}
	delete(c.shapes, target)
	return s, true
}

// ShapesSnapshot 返回当前全部变身登记（还原用；遍历时不持锁，caller 都是
// 回合引擎单 goroutine）。
func (c *TurnCtx) ShapesSnapshot() map[int32]fightShape {
	if c == nil || len(c.shapes) == 0 {
		return nil
	}
	out := make(map[int32]fightShape, len(c.shapes))
	for k, v := range c.shapes {
		out[k] = v
	}
	return out
}

// RestoreShapesForStates 在状态到期清理时检查：若被清的状态是本场战斗的
// 变身来源，则追加一条 80 把外形还原成原始 res_id。
//
// 调用点：状态 tick 到期（回合结束）后，按 ClearShape 的登记判断。
// 客户端 set_resid 只改外观、不会自己恢复，所以还原也必须服务端下发。
func (e *engine) RestoreShapesForStates(clearedKeys []string) {
	if e == nil || e.g == nil || e.ctx == nil || len(clearedKeys) == 0 {
		return
	}
	cleared := make(map[string]bool, len(clearedKeys))
	for _, k := range clearedKeys {
		cleared[k] = true
	}
	for target, sh := range e.ctx.ShapesSnapshot() {
		if !cleared[sh.State] {
			continue
		}
		e.restoreShape(target)
	}
}

// restoreShape 把一个 fighter 的外形还原（发 80，res_id = 原始外形）。
//
// 原始 res_id 从单位表取：英雄用 State.Resid，敌人用 FightEnemy.Resid。
// 取不到时退化为 0 并跳过 —— 宁可不发，也不发一个错误外形把角色变成白块。
func (e *engine) restoreShape(target int32) {
	if e == nil || e.g == nil || e.ctx == nil {
		return
	}
	sh, ok := e.ctx.ClearShape(target)
	if !ok {
		return // 本来就没变身
	}
	orig := sh.OrigResID
	if orig <= 0 {
		log.Printf("fight: 还原外形失败 target=%d（登记时未取到原始 resid）", target)
		return
	}
	e.g.Shapes = append(e.g.Shapes, ShapeRow{Target: target, ResID: orig})
	log.Printf("fight: 还原外形 target=%d res_id=%d", target, orig)
}

// RestoreAllShapes 战斗结束时把所有仍在变身态的 fighter 还原。
// 返回当前动作组里的还原行数（0 = 没有人处于变身）。
func (e *engine) RestoreAllShapes() int {
	if e == nil || e.g == nil || e.ctx == nil {
		return 0
	}
	snap := e.ctx.ShapesSnapshot()
	if len(snap) == 0 {
		return 0
	}
	n := 0
	for target := range snap {
		before := len(e.g.Shapes)
		e.restoreShape(target)
		if len(e.g.Shapes) > before {
			n++
		}
	}
	return n
}

// ClearAllShapes 清空全部变身登记（战斗结束时收尾）。
//
// 回城时 reenterScene 会用存档形象重建角色实体（17 add_player 的 icon 取
// st.Icon），所以这里只需要把服务端登记清掉；但逃跑/掉线路径不一定重建，
// 因此调用方还应把还原行补进收场帧。
func (c *TurnCtx) ClearAllShapes() {
	if c == nil || len(c.shapes) == 0 {
		return
	}
	for k := range c.shapes {
		delete(c.shapes, k)
	}
}
