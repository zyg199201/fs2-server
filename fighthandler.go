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
)

// ActionHandler 一条战斗指令的适配器（设计 §4.2）。
// 返回空 []CastPlan 且无 error 表示"本回合无施法流"，
// 消费方（T4.2 回合引擎）据此跳过施法、回合照常推进。
type ActionHandler interface {
	Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error)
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

// stubHandler 未实现占位：attack/skill/defense/escape/fabao 的真 handler
// 属 T3.2/T3.3/T3.4，就位前返回 error，防止接线后静默空过掩盖缺实现。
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
	"attack":  stubHandler{"attack", "T3.2"},
	"skill":   stubHandler{"skill", "T3.3"},
	"defense": stubHandler{"defense", "T3.3"},
	"escape":  stubHandler{"escape", "T3.4"},
	"hold":    holdHandler{},
	"auto":    holdHandler{},
	"item":    itemHandler{},
	"summon":  summonHandler{},
	"fabao":   stubHandler{"fabao", "T3.3"},
	"catch":   catchHandler{},
}
