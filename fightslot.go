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
// 槽位顺序按 Participants（入场顺序）分配，当前生产入口 StartFight 恒为
// slot0，行为与改造前完全一致。

// fightSlotTable[slotIndex] = {heroOrder, summonOrder, fabaoOrder}
// slot 0 保留旧值 {8,3,4} 保证单人逐字节等价。
//
// 约束（validateSlots 启动期自检）：
//   - slot0 == {fightSelfOrder, fightSummonOrder, fightFabaoOrder}；
//   - hero order 全表不重复、summon order 全表不重复，且 hero 与 summon 不重叠；
//   - hero/summon order ∈ [1,10]；
//   - fabao order 全表不重复（可为任意正整数，允许 >10）。
var fightSlotTable = [][3]int32{
	{8, 3, 4},   // slot0 旧口径：英雄 8 / 灵兽 3 / 法宝 4
	{9, 5, 11},  // slot1
	{10, 7, 12}, // slot2
	{1, 2, 13},  // slot3
	{4, 6, 14},  // slot4
}

// fightSlotForIndex 取第 i 名参战者的槽位；越界退回 slot0（单人等价兜底，
// 正常参战人数由 validateSlots 与 TeamMaxSize 对齐）。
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
