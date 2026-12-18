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
	"fmt"
	"sort"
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
	17: "等待指令结束", // settleTurn：收尾序列首位（关 16,60 等待窗口，与 16 配对）
	18: "当前回合",   // flow：整场最多一次
	19: "回合开始",   // flow：整回合只发一次
	20: "回合结束",   // builder：W6 只在最末一次（回合桶边界）
	42: "技能CD",   // settleTurn：20 之后发本回合施放登记的技能CD（设计 §4.5）
	43: "物品CD",   // 预留：物品 CD 体系 M5 接入（注意 43 是物品CD，不是技能CD提示）
	50: "增加状态",   // builder：addon_id=="die" 即死亡（客户端 die_list）
	51: "清除状态",   // builder：清除状态（含 die 复活语义）
	52: "状态属性",   // builder：状态附加参数（msg[4..]）
	60: "战斗开始",   // flow：formation_self,formation_enemy,scene_id,…,is_fly
	61: "战斗结束",   // 收场：FinishFight / 单人逃跑退出统一发（走客户端演绎闸门，见 fightEndSignal）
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

// parseDamageRow 收录谓词 + 字段解析（DamagesIn 与 compareWithPlan 共用，
// 保证两处对 4/5 行的收录口径完全一致）：组窗口内、id 为 4/5、目标与数值可解析。
func parseDamageRow(c DecodedCmd) (DecodedDamage, bool) {
	if c.Group == 0 || (c.ID != 4 && c.ID != 5) || len(c.Fields) < 3 {
		return DecodedDamage{}, false
	}
	t, err1 := strconv.ParseInt(c.Fields[0], 10, 32)
	v, err2 := strconv.ParseInt(c.Fields[1], 10, 32)
	if err1 != nil || err2 != nil {
		return DecodedDamage{}, false
	}
	return DecodedDamage{
		Cmd:    c.ID,
		Target: int32(t),
		Value:  int32(v),
		Reason: c.Fields[2],
		Extras: append([]string{}, c.Fields[3:]...),
	}, true
}

// DamagesIn 提取 1…2 组窗口内的全部 4/5 行（窗口外的客户端直接丢弃）。
func DamagesIn(cmds []DecodedCmd) []DecodedDamage {
	var out []DecodedDamage
	for _, c := range cmds {
		if d, ok := parseDamageRow(c); ok {
			out = append(out, d)
		}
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

// compareWithPlan 回环比对（B 部分，设计 §4.7-B/§4.8）：composer 产出的命令流
// 经真实串行化（BuildFightMsg）与解码后，与原 CastPlan 意图逐项比对：
//   - 谁施法：13 放法 attacker/skill/force/order 与 plan 顶层字段一致。
//     builder 每组恰发一条 13（内容全同），故条数须等于组数且逐条全比对；
//   - 谁掉血多少：各组 Rows 逐行对齐（目标/数值含正负号/Kind→hp=4、mp=5），
//     暴击标记（4 行附加列表"暴击"）与 EffectRow.Crit 一致；
//   - 谁死亡/逃跑：DeathsIn/EscapesIn 与各组 Dies/Escapes 集合一致（顺序不敏感）。
//
// 只喂合法流（合法性由 fightbuilder.CheckSeq 把守）。已知边界不影响比对：
// 畸形流下解码器会比客户端多看见命令（客户端要求 1 有前置 7，解码器不校验）；
// 组内多条 13 客户端只消费第一条，而 builder 每组恰一条，与逐条全比对一致。
// 15 百分比与 50/51/52 状态细节不在比对范围（§4.7-B 只要求施法/伤害/死亡/逃跑）。
func compareWithPlan(plan *CastPlan, msg string) error {
	cmds := DecodeMsgs(msg)

	// 谁施法：13 放法
	casts := CastsIn(cmds)
	if len(casts) != len(plan.Groups) {
		return fmt.Errorf("回环: 13 放法 %d 条与组数 %d 不符", len(casts), len(plan.Groups))
	}
	want := DecodedCast{Caster: plan.CasterID, Skill: plan.SkillID, Force: plan.Force, Order: plan.Order}
	for i, c := range casts {
		if c != want {
			return fmt.Errorf("回环: 第 %d 条 13 放法不符，期望 %+v 实得 %+v", i+1, want, c)
		}
	}

	return comparePlanDamageDiesEscapes(cmds, plan)
}

// compareTickWithPlan tick 壳回环（T4.6，设计 §4.7③）：ComposeTick 产出的
// 无 11/12/13 壳（DOT 回合结算，基线 _xk_tick 同款）与 CastPlan 意图逐项比对。
// 与 compareWithPlan 的差异仅在"谁施法"一项——tick 壳没有 13 放法，跳过该检查；
// 伤害/死亡/逃跑的比对口径完全一致。
func compareTickWithPlan(plan *CastPlan, msg string) error {
	return comparePlanDamageDiesEscapes(DecodeMsgs(msg), plan)
}

// comparePlanDamageDiesEscapes 伤害/死亡/逃跑三项比对（compareWithPlan 与
// compareTickWithPlan 共用，防两份副本漂移）。
func comparePlanDamageDiesEscapes(cmds []DecodedCmd, plan *CastPlan) error {
	// 谁掉血多少：4/5 行按组窗口序号聚合，逐组与 Rows 对齐
	dmgByGroup := map[int][]DecodedDamage{}
	for _, c := range cmds {
		if d, ok := parseDamageRow(c); ok {
			dmgByGroup[c.Group] = append(dmgByGroup[c.Group], d)
		}
	}
	for gi, g := range plan.Groups {
		got := dmgByGroup[gi+1]
		// 施法者自身扣蓝不显示飘字（composer 过滤，用户口径 2026-12-03）：
		// 期望侧同步排除该行，否则回环会把"已过滤"误报成缺行。
		wantRows := make([]EffectRow, 0, len(g.Rows))
		for _, w := range g.Rows {
			if w.Kind == "mp" && w.Value < 0 && w.Target == plan.CasterID {
				continue
			}
			wantRows = append(wantRows, w)
		}
		if len(got) != len(wantRows) {
			return fmt.Errorf("回环: 第 %d 组 4/5 行 %d 条期望 %d 条", gi+1, len(got), len(wantRows))
		}
		for i, w := range wantRows {
			wantCmd := 4
			switch w.Kind {
			case "mp":
				wantCmd = 5
			case "hp":
			default:
				return fmt.Errorf("回环: 第 %d 组第 %d 行 Kind %q 非 hp/mp（合法流由 compose 拒绝）", gi+1, i+1, w.Kind)
			}
			d := got[i]
			if d.Cmd != wantCmd || d.Target != w.Target || d.Value != w.Value {
				return fmt.Errorf("回环: 第 %d 组第 %d 行不符，期望 %d/%d/%d 实得 %d/%d/%d",
					gi+1, i+1, wantCmd, w.Target, w.Value, d.Cmd, d.Target, d.Value)
			}
			if hasCritExtra(d.Extras) != w.Crit {
				return fmt.Errorf("回环: 第 %d 组第 %d 行暴击标记不符，期望 %v 实得附加列表 %v",
					gi+1, i+1, w.Crit, d.Extras)
			}
		}
		delete(dmgByGroup, gi+1)
	}
	if n := len(dmgByGroup); n > 0 {
		leftover := make([]string, 0, n)
		for g, rs := range dmgByGroup {
			leftover = append(leftover, fmt.Sprintf("组%d×%d条", g, len(rs)))
		}
		sort.Strings(leftover) // map 遍历无序，排序保证错误信息确定
		return fmt.Errorf("回环: 解码流有 %d 个 plan 之外的组带 4/5 行: %s", n, strings.Join(leftover, " "))
	}

	// 谁死亡：各组 Dies 集合（顺序不敏感）。want 侧同样去重，与 got 侧
	// DeathsIn 的全局去重口径对齐（plan 同一目标跨组重复 Dies 不至于假失败）。
	var wantDies []int32
	for _, g := range plan.Groups {
		for _, d := range g.Dies {
			if !hasI32(wantDies, d) {
				wantDies = append(wantDies, d)
			}
		}
	}
	if got := DeathsIn(cmds); !sameI32Set(got, wantDies) {
		return fmt.Errorf("回环: 死亡目标不符，期望 %v 实得 %v", wantDies, got)
	}

	// 谁逃跑：各组 Escapes 集合（顺序不敏感；去重口径同 wantDies）
	var wantEscapes []int32
	for _, g := range plan.Groups {
		for _, e := range g.Escapes {
			if !hasI32(wantEscapes, e) {
				wantEscapes = append(wantEscapes, e)
			}
		}
	}
	if got := EscapesIn(cmds); !sameI32Set(got, wantEscapes) {
		return fmt.Errorf("回环: 逃跑目标不符，期望 %v 实得 %v", wantEscapes, got)
	}

	return nil
}

// hasCritExtra 4/5 行附加列表是否带"暴击"标记。
func hasCritExtra(extras []string) bool {
	for _, e := range extras {
		if e == "暴击" {
			return true
		}
	}
	return false
}

// sameI32Set 集合相等（顺序不敏感；两侧均视为已去重）。
func sameI32Set(got, want []int32) bool {
	if len(got) != len(want) {
		return false
	}
	for _, g := range got {
		if !hasI32(want, g) {
			return false
		}
	}
	return true
}
