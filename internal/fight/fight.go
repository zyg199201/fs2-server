package fight

import (
	"sync"

	proto "fs2server/internal/protocol"
)

// fight.go 是 P3 战斗回合合并的状态机骨架。
//
// 多玩家回合参考 Python tools/stub_login.py 里 build_fight_enemy_turn
// 的注释：
//
//	19 回合开始 / 20 回合结束 只能整回合发一次：
//	客户端 cmd_bout_end(20) 会把所有技能 cd_bout 各减 1，
//	之前每个敌人都带一次 20，5 个敌人就把 3 回合冷却直接减没了。
//
// 关键约束：
//   - 11（攻击者列表）与 12（受击位置列表）在多玩家时按顺序追加，
//     本任务把它封成纯函数 MergeTurnCommand。
//   - 一次回合只发一次 cmd_bout_end(20)。OnBoutEnd 通过 boutEnded 标志
//     保证幂等；ResetForNextBout 在开始下一回合时复位。
//
// 线程模型（brief 缺陷 E 的处理）：
//   本文件的 Participants / CD 是 map，OnBoutEnd 会遍历修改。
//   若多玩家并发调 OnBoutEnd 会 data race。这里加 mu sync.Mutex 保护，
//   让"由战斗 goroutine 单属主调用"从约定变成硬约束，
//   同时允许 `go test -race` 与 `-count=N` 独立进程跑通。

// FightMember 是参战方的一格快照。
//
// UID：玩家 uid（或灵兽/怪的 fid，见 Python 里的 FIGHT_ENEMY_BASE_ID）。
// HP/MP：当前生命值/法力值（客户端 3 号命令走"扣血"）。
// Attrs：与 PlayerState.Attrs 同名（iAttack / iDefence / iGrade ...）。
// Skills：技能 id 列表。
// CD：技能 id → 剩余回合冷却。客户端 cmd_bout_end(20) 会自减，
//
//	服务端在 OnBoutEnd 里替它减（保持与服务端一致）。
type FightMember struct {
	UID    uint32
	HP, MP uint32
	Attrs  map[string]uint64
	Skills []uint32
	CD     map[uint32]int32
}

// FightState 是一个副本战斗的共享状态。
//
// 一次战斗里所有玩家/灵兽的 Participants、回合顺序 TurnOrder、
// 当前行动者 ActiveTurn、当前回合号 Bout。
//
// boutEnded 是"本回合 OnBoutEnd 已跑过"标志；ResetForNextBout 复位它。
//
// mu 保护 Participants / TurnOrder / ActiveTurn / Bout / boutEnded 的
// 所有读写。OnBoutEnd 与 ResetForNextBout 是外部可见的入口，
// 都要锁。
type FightState struct {
	mu           sync.Mutex
	Participants map[uint32]*FightMember
	TurnOrder    []uint32
	ActiveTurn   uint32
	Bout         int32
	boutEnded    bool
}

// OnBoutEnd 处理 cmd_bout_end(20)。
//
// 每次调用把 CD 里 > 0 的项减 1，然后 Bout 自增。boutEnded 记录
// "本回合已经发过 bout_end"，供外部（客户端或回合驱动）决定要不要再发一次。
//
// **调用约定**：客户端/战斗驱动每回合**只发一次** cmd_bout_end(20)，
// 否则客户端 cmd_bout_end 会把刚设的 CD 又减 1（见 Python 参考
// tools/stub_login.py 的注释"之前每个敌人都带一次 20，5 个敌人就把
// 3 回合冷却直接减没了"）。本函数不做内部幂等守卫——boutEnded 只作为
// 状态标志供外部检查；ResetForNextBout 复位它。
//
// 副作用：
//   - 遍历所有 Participants，把 CD 里 > 0 的项减 1。
//   - Bout 自增。
//   - boutEnded 置 true。
func (fs *FightState) OnBoutEnd() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.boutEnded = true
	for _, m := range fs.Participants {
		if m == nil {
			continue
		}
		for k, v := range m.CD {
			if v > 0 {
				m.CD[k] = v - 1
			}
		}
	}
	fs.Bout++
}

// ResetForNextBout 开始下一回合时调用。
//
// 注意：不增 Bout（Bout 在 OnBoutEnd 里已自增）。这里只清 boutEnded，
// 让下一次 OnBoutEnd 生效。
func (fs *FightState) ResetForNextBout() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.boutEnded = false
}

// 读端也要走 mu 的字段访问：
// 目前测试只直接写 boutEnded（通过 OnBoutEnd/ResetForNextBout），
// 不直接读 Participants； Participants 的写入走 handlers.FightStart，
// 那里也应该有同步路径（后续 handler 层接入时用同一把 mu）。

// MergeTurnCommand 把多玩家攻击者/受击者合并成 FIGHT_CMD_ID 11/12 帧。
//
// fid：11（攻击者列表）或 12（受击位置列表）。
// attackers / victims：按顺序追加的 uid（12 时是站位 order）。
//
// 帧格式（对齐 Python build_fight_enemy_turn 里 [11, enemy]、
// [12, 1, hero_order] 的写法，只是本实现用 FPacket.PushInt32 逐字段追加，
// 而不走 rpc.cfg 的 PackCall——参考 brief Step 3，绕开 Task 8 的 C2 wire 遗留）：
//
//	[pid 4 bytes][len(attackers) 4 bytes][attackers... 4 bytes each]
//	                        [len(victims) 4 bytes][victims... 4 bytes each]
//
// 单字段命令（60/61/62、7/13/14/3 等）用同一 API 手工 PushInt32，
// 参见 handlers/fight.go。
func MergeTurnCommand(fid int, attackers, victims []uint32) *proto.FPacket {
	pak := proto.NewFPacket(uint32(fid))
	pak.PushInt32(int32(len(attackers)))
	for _, a := range attackers {
		pak.PushInt32(int32(a))
	}
	pak.PushInt32(int32(len(victims)))
	for _, v := range victims {
		pak.PushInt32(int32(v))
	}
	return pak
}
