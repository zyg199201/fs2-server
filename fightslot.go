package fs2server

import "fmt"

// fightslot.go —— 我方 force=1 的站位槽位表（S2-39）。
//
// 一张战斗最多 TeamMaxSize(5) 名参战玩家，每人带 1 名英雄 + 1 只出战灵兽 +
// 1 件出战法宝。客户端 62 帧用 (force, order) 定位英雄/灵兽的格子：
//
//	delta_x = (order-1) % 5, delta_y = (order-1) / 5
//
// （与 Python 基线 stub_login.py:2495-2545 一致）。同 force 内两个 62 单位
// 抢占同一 order 会重叠站位，所以 hero/summon 的 order 必须互不重复且限制在
// 1..10（前两排）内。
//
// 法宝不走 62（走 64 添加法宝），客户端按 owner 的 force/order 自动定位漂浮位，
// 因此 fabao 槽位只用于服务端 Ctx 登记/寻址，允许 >10。slot0 的 fabao=4 与
// 其余槽位的 hero=4 占同一 order：这是 slot0 必须逐字节保持 {8,3,4}（单人
// 等价）导致的唯一一次交叉，法宝无实体站位，不影响客户端表现；validateSlots
// 只要求 fabao 之间互不重复。
//
// 槽位下标 = 队伍头像位 pos（0..4，见 TeamManager.MemberPos），不是
// Participants 下标：队友发起战斗时发起者会排到 participants[0]，按下标分配
// 会让它占掉 1P 的中间列。阵型口径（玩家定稿 2026-12-15）：
//
//	1P 居中列 x2、2P 左一 x1、3P 右一 x3、4P 最左 x0、5P 最右 x4
//
// 英雄站后排（delta_y=1、order 6..10），宠物站同一列的前排
// （delta_y=0、order 1..5），即宠物恒在「归属玩家 → 敌方」之间。屏幕从左到右
// 为 4P-2P-1P-3P-5P，少人时按 pos 就位、不压缩：4 人即 x0..x3、
// 3 人即 2P-1P-3P（x1..x3）、2 人即 2P-1P。没带灵兽的玩家前排格空着。
//
// 该表只在未设阵法时生效；有阵法时英雄/灵兽按阵眼号就位（LineupSeatOrder）。

// fightSlotTable[pos] = {heroOrder, summonOrder, fabaoOrder}
// pos 0 保留旧值 {8,3,4} 保证单人逐字节等价（order 8 = 中列后排，
// order 3 = 中列前排，正是玩家正前方一格）。
//
// 约束（validateSlots 启动期自检）：
//   - slot0 == {fightSelfOrder, fightSummonOrder, fightFabaoOrder}；
//   - hero order 全表不重复、summon order 全表不重复，且 hero 与 summon 不重叠；
//   - hero/summon order ∈ [1,10]；
//   - fabao order 全表不重复（可为任意正整数，允许 >10）。
var fightSlotTable = [][3]int32{
	{8, 3, 4},   // 1P 中列：英雄 8(x2,y1) / 灵兽 3(x2,y0) / 法宝 4
	{7, 2, 11},  // 2P 左一：英雄 7(x1,y1) / 灵兽 2(x1,y0)
	{9, 4, 12},  // 3P 右一：英雄 9(x3,y1) / 灵兽 4(x3,y0)
	{6, 1, 13},  // 4P 最左：英雄 6(x0,y1) / 灵兽 1(x0,y0)
	{10, 5, 14}, // 5P 最右：英雄 10(x4,y1) / 灵兽 5(x4,y0)
}

// fightSlotForIndex 取队伍头像位 pos 的槽位；越界退回 slot0（单人等价兜底，
// 正常参战人数由 validateSlots 与 TeamMaxSize 对齐）。
//
// 参数名沿用 Index 是历史包袱：它吃的是「头像位 pos」而不是 Participants 下标，
// 调用点见 StartPartyFight（s.Teams.MemberPos）。
func fightSlotForIndex(i int) [3]int32 {
	if i >= 0 && i < len(fightSlotTable) {
		return fightSlotTable[i]
	}
	return fightSlotTable[0]
}

// fightSlotHeroOrder / fightSlotSummonOrder / fightSlotFabaoOrder 是
// fightSlotForIndex 的三元快捷方式，避免调用点出现魔法下标。
func fightSlotHeroOrder(slot [3]int32) int32   { return slot[0] }
func fightSlotSummonOrder(slot [3]int32) int32 { return slot[1] }
func fightSlotFabaoOrder(slot [3]int32) int32  { return slot[2] }

// ValidateFightSlots 供 cmd/fs2server 启动期调用：槽位表非法时直接 Fatal，
// 绝不让重叠站位/越界 order 带进生产。
func ValidateFightSlots() error {
	return validateSlots()
}

// validateSlots 校验站位槽位表（见 fightSlotTable 注释里的约束）。
func validateSlots() error {
	if len(fightSlotTable) != TeamMaxSize {
		return fmt.Errorf("fightSlotTable 长度 %d != TeamMaxSize %d", len(fightSlotTable), TeamMaxSize)
	}
	slot0 := fightSlotTable[0]
	if slot0[0] != fightSelfOrder || slot0[1] != fightSummonOrder || slot0[2] != fightFabaoOrder {
		return fmt.Errorf("fightSlotTable[0]=%v 必须等于旧口径 {%d,%d,%d}",
			slot0, fightSelfOrder, fightSummonOrder, fightFabaoOrder)
	}
	heroes := map[int32]int{}
	summons := map[int32]int{}
	fabaos := map[int32]int{}
	for i, slot := range fightSlotTable {
		hero, summon, fabao := slot[0], slot[1], slot[2]
		if hero < 1 || hero > 10 {
			return fmt.Errorf("slot%d hero order=%d 越界（要求 1..10）", i, hero)
		}
		if summon < 1 || summon > 10 {
			return fmt.Errorf("slot%d summon order=%d 越界（要求 1..10）", i, summon)
		}
		if hero == summon {
			return fmt.Errorf("slot%d hero/summon order 同为 %d", i, hero)
		}
		if fabao <= 0 {
			return fmt.Errorf("slot%d fabao order=%d 非法", i, fabao)
		}
		if j, ok := heroes[hero]; ok {
			return fmt.Errorf("slot%d 与 slot%d hero order=%d 重复", i, j, hero)
		}
		if j, ok := summons[summon]; ok {
			return fmt.Errorf("slot%d 与 slot%d summon order=%d 重复", i, j, summon)
		}
		if j, ok := fabaos[fabao]; ok {
			return fmt.Errorf("slot%d 与 slot%d fabao order=%d 重复", i, j, fabao)
		}
		heroes[hero] = i
		summons[summon] = i
		fabaos[fabao] = i
	}
	for h, i := range heroes {
		if j, ok := summons[h]; ok {
			return fmt.Errorf("slot%d hero order=%d 与 slot%d summon order 重叠（同 force 62 站位冲突）", i, h, j)
		}
	}
	return nil
}
