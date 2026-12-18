package fightbuilder

import "fmt"

// seqcheck.go —— 战斗命令流序列守卫（Python fight_seq_check.py 的 S/K/T 核心规则）。
// 完整规则 S/K/P/T/I 有 964 行，这里只实现能挡住"卡战斗回归"的关键子集：
//   S：命令必须是 [int, ...] 且编号合法
//   K：7..8 施法框架必须配对、13 必须在 1..2 内、15 必须在 1..2 内
//   T：20 最多出现一次（回合桶边界）；19 最多一次；18 最多一次

// CheckSeq 校验一条命令流（来自 WireBuilder.Build 或手工拼装）。
func CheckSeq(cmds []Cmd) error {
	inAction := false
	inCast := false
	n19, n20, n18 := 0, 0, 0
	for i, c := range cmds {
		if len(c) == 0 {
			return fmt.Errorf("S: 第 %d 条命令为空", i)
		}
		id, ok := c[0].(int)
		if !ok {
			return fmt.Errorf("S: 第 %d 条命令首字段不是 int: %T", i, c[0])
		}
		switch id {
		case 1:
			if inAction {
				return fmt.Errorf("K: 第 %d 条重复的动作列表开始(1)", i)
			}
			inAction = true
		case 2:
			if !inAction {
				return fmt.Errorf("K: 第 %d 条动作列表结束(2) 没有对应的开始(1)", i)
			}
			inAction = false
		case 7:
			if inCast {
				return fmt.Errorf("K: 第 %d 条重复的施法开始(7)", i)
			}
			inCast = true
		case 8:
			if !inCast {
				return fmt.Errorf("K: 第 %d 条施法结束(8) 没有对应的开始(7)", i)
			}
			inCast = false
		case 13:
			if !inAction {
				return fmt.Errorf("K: 第 %d 条放法(13) 必须在动作列表 1..2 内", i)
			}
		case 15:
			if !inAction {
				return fmt.Errorf("K: 第 %d 条属性(15) 必须在动作列表 1..2 内（客户端会丢弃）", i)
			}
		case 76:
			// 同袍蓝字浮字（fight_protocol.lua.dec:482「同袍」→ float_tip_list）：
			// 要挂到 cur_action 上才会进协程播放，脱离 1..2 会被丢弃。
			if !inAction {
				return fmt.Errorf("K: 第 %d 条同袍浮字(76) 必须在动作列表 1..2 内", i)
			}
		case 40:
			// 即时添加战士（fight_protocol.lua.dec「即时添加战士」分支）：客户端
			// 要求 cur_action 上下文（挂在 add_fighter_list），脱离 1..2 会被丢弃。
			if !inAction {
				return fmt.Errorf("K: 第 %d 条即时添加战士(40) 必须在动作列表 1..2 内", i)
			}
		case 18:
			n18++
			if n18 > 1 {
				return fmt.Errorf("T: 当前回合(18) 出现多次（客户端回合数会跳号）")
			}
		case 19:
			n19++
			if n19 > 1 {
				return fmt.Errorf("T: 回合开始(19) 出现多次（CD/状态减倍）")
			}
		case 20:
			n20++
			if n20 > 1 {
				return fmt.Errorf("T: 回合结束(20) 出现多次（CD/状态减倍）")
			}
		}
	}
	if inAction {
		return fmt.Errorf("K: 动作列表(1) 未闭合（缺 2）")
	}
	if inCast {
		return fmt.Errorf("K: 施法(7) 未闭合（缺 8）")
	}
	return nil
}
