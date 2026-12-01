// fightdecoder.go —— 战斗命令流解码器（仅供测试：解码回环 oracle，不参与线上逻辑）。
// 解析规则唯一权威：客户端 _offline/exported/game/fight/fight_protocol.lua.dec 全文——
//
//	";" 分隔消息、"," 分隔字段（message_split_char / split_char）；
//	首列数字 id 查 FIGHT_CMD_ID（fight_const.lua.dec:200，Lua 1-based）得中文名，
//	查不到或非数字时原文直通（如"战斗立即结束"，无数字 id）；
//	7…8 施法窗口：11 攻击者列表 / 12 受击位置列表挂在窗口上（cur_skill_info）；
//	1…2 动作组窗口：cur_action 语义——13 放法 / 3 受击 / 4 加血 / 5 加法 /
//	15 属性 / 50 增加状态 / 51 清除状态 / 52 状态属性 / 82 死亡离场 / 83 逃跑
//	等只有落在窗口内才被客户端消费，窗口外直接丢弃。
//
// 客户端 UI 特有分支不移植（69 定制操作项注入、特效/粒子/说话/缩放/变身/震屏等——
// 服务端不会发；真需要时在测试里按 Fields 原始字段断言即可）。
//
// 用法：fightbuilder.WireBuilder / fightflow 的产物（321 帧体）→ DecodeMsgs →
// 与构造意图逐项比对（谁施法/谁掉血多少/谁死亡/谁逃跑），作为回环 oracle
// 供 T3/T4 的 handler 测试复用（设计 §4.7-B/§4.8）。
// 放独立非 _test 文件的原因：本包 internal 测试与外部 test/ 集成测试（package test，
// import fs2server）都要复用导出符号，_test 文件对外部包不可见。
package fs2server

import (
	"errors"
	"strconv"
	"strings"
)

// fightCmdNames 数字 id → 命令中文名，与客户端 FIGHT_CMD_ID 对应（fight_const.lua.dec:200）。
// 只收录服务端会发（或近期会发）的命令，注释标注发送方；对照 WireBuilder.Build /
// StartFight 实际发送集合裁剪。
var fightCmdNames = map[int]string{
	1:  "动作列表开始", // builder：每组一次（开 cur_action）
	2:  "动作列表结束", // builder：每组一次
	3:  "受击",     // builder：W3 自动收集真受击目标
	4:  "加血",     // builder：伤害/治疗（负=伤害），暴击标记在附加列表
	5:  "加法",     // builder：法力变动
	6:  "准备完毕",   // flow：独立命令，不属于 66 的 fighter_id 列表
	7:  "施法开始",   // builder/flow：开施法窗口（cur_skill_info）
	8:  "施法结束",   // builder/flow：关施法窗口
	10: "技能准备",   // 预留：T4 状态/CD 回合结算
	11: "攻击者列表",  // builder：挂 7…8 窗口（cur_skill_info，非 cur_action）
	12: "受击位置列表", // builder：落点 (force,order) 成对，挂 7…8 窗口
	13: "放法",     // builder：施法动画与特效唯一开关，必须在 1…2 内
	15: "属性",     // builder/flow：iHpPercent/iMpPercent 等百分比
	16: "等待指令开始", // flow：等玩家 325 指令
	17: "等待指令结束", // 预留：与 16 配对
	18: "当前回合",   // flow：整场最多一次
	19: "回合开始",   // flow：整回合只发一次
	20: "回合结束",   // builder：W6 只在最末一次（回合桶边界）
	42: "技能CD",   // 预留：T4 CD 结算
	43: "物品CD",   // 预留
	50: "增加状态",   // builder：addon_id=="die" 即死亡（客户端 die_list）
	51: "清除状态",   // builder：清除状态（含 die 复活语义）
	52: "状态属性",   // builder：状态附加参数（msg[4..]）
	60: "战斗开始",   // flow：formation_self,formation_enemy,scene_id,…,is_fly
	61: "战斗结束",   // 预留：与"战斗立即结束"互斥（FinishFight 只发后者）
	62: "添加战士",   // flow：fighter_id,name,force,order,shape_id[,name_color]
	64: "添加法宝",   // 预留：M5 法宝参战
	65: "战斗目的",   // flow：UTF-8（Python 踩坑：GBK 会乱码）
	66: "可操作列表",  // flow：从第 2 字段起必须是已登记 fighter_id
	67: "技能列表",   // flow：[67, uid, skillId...]
	70: "操作面板",   // flow：必须英文操作名（attack/skill/…）
	82: "死亡离场",   // builder：配合 50,die 播倒地
	83: "逃跑",     // builder
}

// DecodedCmd 一条解码后的命令。Fields 是去掉首列命令 id 后的原始字段
// （即客户端 msg[2..]，空字段原样保留——如 "62,…,9," 的尾空对应客户端 msg[7]）。
// Cast/Group 是窗口标记（移植 cur_skill_info / cur_action 语义）：
// Cast=所在 7…8 施法窗口序号（1 起），Group=所在 1…2 动作组序号（1 起）；
// 边界命令（7/8/1/2）与窗口外命令为 0。
type DecodedCmd struct {
	ID     int
	Name   string
	Fields []string
	Cast   int
	Group  int
}

// DecodeMsgs 把 321 帧体（";" 分隔消息、"," 分隔字段）解码成命令序列。
// 只做忠实解析不做序列校验（合法性由 fightbuilder.CheckSeq 把守）；
// 空消息段跳过；未知数字 id 与非数字首列 Name 保留原文（与客户端直通一致）。
func DecodeMsgs(msgString string) []DecodedCmd {
	out := []DecodedCmd{}
	castSeq, groupSeq := 0, 0
	inCast, inGroup := false, false
	for _, seg := range strings.Split(msgString, ";") {
		if seg == "" {
			continue
		}
		fs := strings.Split(seg, ",")
		id, name := 0, fs[0]
		if n, err := strconv.Atoi(fs[0]); err == nil {
			id = n
			if cn, ok := fightCmdNames[n]; ok {
				name = cn
			}
		}
		switch id {
		case 7: // 施法开始：cur_skill_info 开窗（边界自身不算窗口内）
			castSeq++
			inCast = true
			out = append(out, DecodedCmd{ID: id, Name: name, Fields: fs[1:]})
		case 8: // 施法结束
			inCast = false
			out = append(out, DecodedCmd{ID: id, Name: name, Fields: fs[1:]})
		case 1: // 动作列表开始：cur_action 开窗（客户端还要求已有 cur_skill_info）
			groupSeq++
			inGroup = true
			out = append(out, DecodedCmd{ID: id, Name: name, Fields: fs[1:]})
		case 2: // 动作列表结束
			inGroup = false
			out = append(out, DecodedCmd{ID: id, Name: name, Fields: fs[1:]})
		default:
			c, g := 0, 0
			if inCast {
				c = castSeq
			}
			if inGroup {
				g = groupSeq
			}
			out = append(out, DecodedCmd{ID: id, Name: name, Fields: fs[1:], Cast: c, Group: g})
		}
	}
	return out
}

// DecodedDamage 一条 4 加血/5 加法行，字段位置语义对齐客户端「加血/加法」分支：
// msg[2]=目标、msg[3]=数值（负=伤害）、msg[4]=reason、msg[5..]=附加列表
// （builder 的"暴击"标记落在附加列表，reason 恒为空串）。
type DecodedDamage struct {
	Cmd    int
	Target int32
	Value  int32
	Reason string
	Extras []string
}

// DamagesIn 提取 1…2 组窗口内的全部 4/5 行（窗口外的客户端直接丢弃）。
func DamagesIn(cmds []DecodedCmd) []DecodedDamage {
	var out []DecodedDamage
	for _, c := range cmds {
		if c.Group == 0 || (c.ID != 4 && c.ID != 5) || len(c.Fields) < 3 {
			continue
		}
		t, err1 := strconv.ParseInt(c.Fields[0], 10, 32)
		v, err2 := strconv.ParseInt(c.Fields[1], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, DecodedDamage{
			Cmd:    c.ID,
			Target: int32(t),
			Value:  int32(v),
			Reason: c.Fields[2],
			Extras: append([]string{}, c.Fields[3:]...),
		})
	}
	return out
}

// DecodedCast 一条 13 放法行，字段位置语义对齐客户端「放法」分支：
// msg[2]=attacker_id、msg[3]=skill_id、msg[4]/msg[5]=落点 center_pos (force,order)，
// 即 Fields=[attacker, skill, force, order]。
type DecodedCast struct {
	Caster int32
	Skill  string
	Force  int32
	Order  int32
}

// CastsIn 提取 1…2 组窗口内的全部 13 放法行。
func CastsIn(cmds []DecodedCmd) []DecodedCast {
	var out []DecodedCast
	for _, c := range cmds {
		if c.Group == 0 || c.ID != 13 || len(c.Fields) < 4 {
			continue
		}
		a, err := strconv.ParseInt(c.Fields[0], 10, 32)
		f, err1 := strconv.ParseInt(c.Fields[2], 10, 32)
		o, err2 := strconv.ParseInt(c.Fields[3], 10, 32)
		if err != nil || err1 != nil || err2 != nil {
			continue
		}
		out = append(out, DecodedCast{Caster: int32(a), Skill: c.Fields[1],
			Force: int32(f), Order: int32(o)})
	}
	return out
}

// DeathsIn 提取死亡目标：50 增加状态且 addon_id=="die"（客户端 die_list），
// 按出现顺序去重。
func DeathsIn(cmds []DecodedCmd) []int32 {
	var out []int32
	for _, c := range cmds {
		if c.Group == 0 || c.ID != 50 || len(c.Fields) < 2 || c.Fields[1] != "die" {
			continue
		}
		t, err := strconv.ParseInt(c.Fields[0], 10, 32)
		if err != nil {
			continue
		}
		if !hasI32(out, int32(t)) {
			out = append(out, int32(t))
		}
	}
	return out
}

// EscapesIn 提取 83 逃跑目标（客户端 escape_list）。
func EscapesIn(cmds []DecodedCmd) []int32 {
	var out []int32
	for _, c := range cmds {
		if c.Group == 0 || c.ID != 83 || len(c.Fields) < 1 {
			continue
		}
		t, err := strconv.ParseInt(c.Fields[0], 10, 32)
		if err != nil {
			continue
		}
		if !hasI32(out, int32(t)) {
			out = append(out, int32(t))
		}
	}
	return out
}

// hasI32 列表去重判断（解码器本地辅助，fightbuilder.containsI32 不导出）。
func hasI32(xs []int32, v int32) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// errLoopPending B 部分哨兵错误：防止骨架被误当比对通过。
var errLoopPending = errors.New("解码回环比对待实现：T2.2 composer 合入后由 T2.4b 补齐")

// compareWithPlan 回环比对骨架（B 部分，设计 §4.8）：把 composer 产出的命令流
// 解码后与原 CastPlan 意图逐项比对——谁施法（CastsIn）/谁掉血多少（DamagesIn）/
// 谁死亡（DeathsIn）/谁逃跑（EscapesIn）及 15 百分比、50/51/52 状态。
// A 部分解码器与提取器已就绪并测试；实现等 T2.2 的 CastPlan→WireBuilder
// 机械映射定型后填写（提取器无需改动）。
func compareWithPlan(plan *CastPlan, msg string) error {
	_ = plan
	_ = DecodeMsgs(msg) // 提前接线，防止签名漂移
	return errLoopPending
}
