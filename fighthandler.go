package fs2server

// fighthandler.go —— 指令适配层：ActionHandler 接口与注册表（设计 §4.2，Task 3.1）。
//
// 每条 325 指令一个 handler，实现统一接口，只依赖 TurnCtx、只产出 CastPlan；
// composer（T2.2）负责把 CastPlan 机械映射成命令流。新增指令 = 新增一个 handler，
// 不碰引擎。本文件只建接口与注册表，HandleFightCmd 的接线属 T4.2 回合引擎，
// 现有 325 流程保持不动。

import (
	"fmt"
	"log"
	"math"
)

// ActionHandler 一条战斗指令的适配器（设计 §4.2）。
// 返回空 []CastPlan 且无 error 表示"本回合无施法流"，
// 消费方（T4.2 回合引擎）据此跳过施法、回合照常推进。
type ActionHandler interface {
	Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error)
}

// attackSkillID 普攻的 13 放法动画 id：client_skill 表内存在的战击动画 id
// （设计 §3.2，已验证），客户端据此播冲刺/挥砍特效。
const attackSkillID = "1110101"

// attackHandler 普攻（设计 §3.2）：单动作组，伤害 = Attrs["iAttack"] 固定值
// （手册不规定普攻公式，属服务端自由度；不加浮动，固定值先跑通，浮动属调参）。
// 按 §4.7① damage 模板：负 4 行（hit=true 进 3 受击）与 15 iHpPercent 行成对，
// 血条按伤害后百分比计算（0 下限）——composer 只补 die 的血条 0，普通伤害的
// 15 行归 handler。目标 = cmd.Force/Order 经 FighterAt 换算 fighter_id；
// 寻址失败、缺属性、缺血量信息一律 error（客户端不会发无效目标，发了就是异常，
// 不静默改打别的目标）。注意：客户端 auto 热键选目标（random_get_fighter_id）
// 不过滤 is_die，可能发来已死目标——消费侧（T4.2）需定策略（error 兜底或换目标），
// 避免无意保留旧"静默改打"fallback 与本口径打架。死亡结算（Dies/82）不在此处，
// 属 T4.2 回合引擎。
type attackHandler struct{}

func (attackHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	target, ok := ctx.FighterAt(cmd.Force, cmd.Order)
	if !ok {
		return nil, fmt.Errorf("fight: attack 目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
	}
	atk, ok := ctx.AttrOf(cmd.OpID, "iAttack")
	if !ok {
		return nil, fmt.Errorf("fight: attack 施法者 %d 无 iAttack 属性（状态源未注入或属性缺失）", cmd.OpID)
	}
	if atk > math.MaxInt32 {
		return nil, fmt.Errorf("fight: attack 施法者 %d iAttack=%d 超出 int32", cmd.OpID, atk)
	}
	dmg := int32(atk)
	hp, maxHP, ok := ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return nil, fmt.Errorf("fight: attack 目标 %d 无血量信息", target)
	}
	if hp <= 0 {
		return nil, fmt.Errorf("fight: attack 目标 %d 已死亡，不可选中", target)
	}
	// 伤害后血条百分比：remain 钳 0 下限；乘法走 int64 防 int32 回绕
	//（remain 上界为 maxHP，>~2.1×10⁷ 时 int32 溢出）
	remain := hp - dmg
	if remain < 0 {
		remain = 0
	}
	pct := int32(int64(remain) * 100 / int64(maxHP))
	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  attackSkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Groups: []ActionGroup{{
			Rows:     []EffectRow{{Target: target, Value: -dmg, Kind: "hp", Hit: true}},
			Percents: []PercentRow{{Target: target, Prop: "iHpPercent", Value: pct}},
		}},
	}
	return []CastPlan{plan}, nil
}

// holdHandler 待机（hold/auto 共用）：玩家放弃本回合操作，不产出任何施法流。
type holdHandler struct{}

func (holdHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: %s 指令：待机，本回合无 CastPlan", cmd.Action)
	return nil, nil
}

// itemHandler 使用物品（TODO M5：接入背包/药品消耗后改为真实产出）。
type itemHandler struct{}

func (itemHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: item 指令暂未接入，本回合空过")
	return nil, nil
}

// summonHandler 召唤灵兽（TODO M5：灵兽体系接入后实现）。
type summonHandler struct{}

func (summonHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: summon 指令未接入（TODO M5：灵兽召唤），本回合空过")
	return nil, nil
}

// catchHandler 捕捉灵兽（TODO M5：灵兽体系接入后实现）。
type catchHandler struct{}

func (catchHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: catch 指令未接入（TODO M5：捕捉灵兽），本回合空过")
	return nil, nil
}

// escapeSkillID 逃跑的 13 放法键：内置键（fight_protocol.lua.dec:49 客户端 escape
// 操作项自带 skill 键 escape，与 hold→xuli 同构）；client_skill 表无逃跑技，
// 客户端对表外 id 静默跳过特效（action_effect.lua.dec:87），逃跑演出由 83 驱动。
const escapeSkillID = "escape"

// defenseHandler 防御（设计 §3.2）：无动作组，只在 TurnCtx 给施法者置本回合
// 免伤标志，敌方结算（enemyTurn）读到后把伤害减半；标志回合收尾清除
// （现接线在 HandleFightCmd 尾部与回合推进同点，T4.2 回合引擎接管后同口径）。
type defenseHandler struct{}

func (defenseHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ctx.SetFlag(cmd.OpID, FlagDefending)
	return nil, nil
}

// escapeHandler 逃跑（设计 §3.2）：动作组内 83,uid（客户端有逃跑演出：目标转身
// 跑出场外+公告，见手册 §9.3），13 用内置键 escapeSkillID；同时在 TurnCtx 置
// FlagEscapeRequested 收场标记。handler 只产出 CastPlan（设计 §4.2）——
// FinishFight 收场（回血蓝/回场景/不记斩妖）不在 handler 里调：现接线是
// HandleFightCmd 在敌方反击前读标记调 FinishFight(sess,false)，T4.2 回合引擎
// 接入注册表后由结算统一消费。
type escapeHandler struct{}

func (escapeHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ctx.SetFlag(cmd.OpID, FlagEscapeRequested)
	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  escapeSkillID,
		// 逃跑不带目标（客户端发包 0,0），13 落点用自施法口径（同 enemyTurn 打玩家）
		Force: 1,
		Order: fightSelfOrder,
		Groups: []ActionGroup{{
			Escapes: []int32{cmd.OpID},
		}},
	}
	return []CastPlan{plan}, nil
}

// stubHandler 未实现占位：skill/fabao 的真 handler 属 T3.3，就位前返回 error，
// 防止接线后静默空过掩盖缺实现。
// fabao 最终复用 skillHandler（设计 §4.2），T3.3 完成时一并替换。
type stubHandler struct {
	action string // 所属指令名（错误信息用）
	task   string // 负责实现的任务号
}

func (h stubHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	return nil, fmt.Errorf("fight: %s 指令未实现（%s 就位后替换占位）", h.action, h.task)
}

// actionHandlers 指令注册表：键集合必须与 fightCmdWhitelist 十值一致
// （由 TestActionHandlersCoverWhitelist 守护）。
var actionHandlers = map[string]ActionHandler{
	"attack":  attackHandler{},
	"skill":   stubHandler{"skill", "T3.3"},
	"defense": defenseHandler{},
	"escape":  escapeHandler{},
	"hold":    holdHandler{},
	"auto":    holdHandler{},
	"item":    itemHandler{},
	"summon":  summonHandler{},
	"fabao":   stubHandler{"fabao", "T3.3"},
	"catch":   catchHandler{},
}
