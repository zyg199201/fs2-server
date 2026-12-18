package handlers

import (
	"fs2server"
	fightpkg "fs2server/internal/fight"
	proto "fs2server/internal/protocol"
)

// handlers/fight.go 是 P3 战斗回合合并层的 rpc fid → 业务处理分派。
//
// embed/rpc.cfg 里 module:module/fight/main 与 module:module/fight/lineup 的
// 战斗相关 fid（实测值，由 Task 16 报告 grep 记录）：
//
//	rpc_server_fight_cmd             fid 325, arg_count 6 (战斗指令帧，客户端→服务端)
//	rpc_client_fight_msg             fid 321, arg_count 2 (战斗消息，服务端→客户端)
//	rpc_client_play_fight_replay     fid 322, arg_count 3 (回放)
//	rpc_client_start_replay          fid 323, arg_count 2
//	rpc_server_draw_done             fid 324, arg_count 1 (抽卡完成)
//	rpc_server_lineup_info           fid 1071, arg_count 1 (阵型)
//	rpc_server_lineup_set_default    fid 1072, arg_count 2
//
// 但 rpc.cfg **没有** FIGHT_CMD_ID（11/12/19/20/60/61/62 等）这个概念——
// 那些是客户端 fight_const.lua 里的 wire 层编号，走 rpc_server_fight_cmd(325)
// 的参数（一个字符串流），不是 rpc.cfg 里的独立 fid。
//
// 本任务的 MergeTurnCommand 绕开 PackCall，直接手工构造 FPacket，
// 见 fight.go。真实接入要等 Task 8 C2 wire 错位修复 + 抓真实
// C2S 包确认 325 的参数布局。
//
// #72 注记（纯桩/死代码定性）：本文件 FightStart 与 RegisterFightHandlers
// 是 T1 时代骨架，从未接线（main.go 只调 RegisterFightHandlers 空注册）。
// 真实战斗实现在 fs2server 包回合引擎——HandleFightCmd（fightturn.go:187，
// pid=325，由战斗 session 层分派），不走本文件的 dispatch。保留骨架仅为
// main.go 调用不炸；后续接入副本开战（rpc_server_enter_copy 链路）时重写。

// FightStart 处理副本进入后开战斗。
//
// 从 PlayerActor 拷贝出 FightMember：uid / HP / MP / Attrs / Skills，
// CD 表初始化空 map（Python 侧 cd_bout 由客户端 cmd_bout_end 自减，
// 服务端只在 OnBoutEnd 里替它减）。
//
// 并发：Participants 写入应在 fsm.mu 下完成；本 handler 目前是骨架占位，
// 直接写 map 不安全。后续接入真实战斗 goroutine 时改成：
//
//	fsm.mu.Lock(); defer fsm.mu.Unlock();
//	fsm.Participants[a.UID] = &FightMember{...}
type FightStart struct {
	FSM *fightpkg.FightState
	Cfg *proto.RpcConfig
}

func (h FightStart) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FSM == nil || a == nil || a.State == nil {
		return
	}
	// 死亡占位入口尚未绑定任何 C2S wire 参数；拒绝携带实参的调用，
	// 避免未定义输入被静默忽略。真实接入时按抓包布局替换为精确解包。
	if !guardArgCount(a, "fight_start", args, 0, 0) {
		return
	}
	_ = h.Cfg
	// 骨架占位：见上方注释里的 TODO 段落。
	// 真实实现应在 fsm.mu 下写入 Participants；这里保持骨架空转，
	// 由 Task 17+ 接入战斗驱动 goroutine 时再落地。
}

// RegisterFightHandlers 把战斗相关 handler 按名字注册进 dispatch 表。
//
// brief Step 4 原样：空函数占位。真实 fid 待抓包确认后按名字注册
// （rpc_server_fight_cmd fid 325 是最有可能的入口，但 wire 布局未定案，
// 本任务不臆造绑定关系）。
//
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败）。
func RegisterFightHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, fsm *fightpkg.FightState) {
	// rpc.cfg 中战斗相关 fid：具体编号 Task 16 启动时从 rpc_cfg.go 载入后按名分派
	_ = dispatch
	_ = cfg
	_ = fsm
}
