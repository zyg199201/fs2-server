package fs2server

// lineup_battle.go —— 组队阵法的战斗接入（站位 + 属性加成）。
//
// 规则（客户端 info_zhenyan / info_zhenfa 口径）：
//   - 站位：队伍阵法给每个阵眼一个位置号 order（1..15），人k = 队伍 pos k-1 的
//     英雄位、宠k = 同队 pos k-1 的出战灵兽位（见 LineupSeatOrder）；
//   - 加成：阵眼占用者存活时，把该阵眼属性（按队长该阵等级取第 N 档数值）
//     加给全队每个玩家的英雄与灵兽（客户端说明：「可增加您与您灵兽X」）。
//
// 全部为「无阵法即恒等」的增量：LineupID=0 时 Attr 与站位都不受影响。

// battleLineup 取本场使用的队伍阵法与等级：阵法来自触发者所在队伍，
// 等级取队长玩家在该阵上的等级（1..5）。无队伍/无阵法返回 (0, 1)。
func (svc *FightService) battleLineup(triggerUID uint32) (int32, int32) {
	if svc.Server == nil || svc.Teams == nil {
		return 0, 1
	}
	lineupID := svc.Teams.LineupForMember(triggerUID)
	if lineupID == 0 {
		return 0, 1
	}
	if _, ok := LineupCfgOf(lineupID); !ok {
		return 0, 1
	}
	level := int32(1)
	if leader := svc.Teams.LeaderUIDOf(triggerUID); leader != 0 && svc.World != nil {
		if a := svc.World.ByUID(leader); a != nil && a.State != nil {
			if lv := a.State.LineupLevel(lineupID); lv > 0 {
				level = lv
			}
		}
	}
	return lineupID, level
}

// pickFreeOrder 从 preferred 开始找一个未被占用的站位（1..LineupMaxOrder），
// 并立刻占位。用于阵法座号缺失/旧槽位表与阵眼冲突时的兜底。
func pickFreeOrder(preferred int32, used map[int32]bool) int32 {
	if preferred < 1 || preferred > LineupMaxOrder {
		preferred = 1
	}
	for o := preferred; o <= LineupMaxOrder; o++ {
		if !used[o] {
			used[o] = true
			return o
		}
	}
	for o := int32(1); o < preferred; o++ {
		if !used[o] {
			used[o] = true
			return o
		}
	}
	used[preferred] = true // 理论上 15 个位够 10 个单位，兜底不 panic
	return preferred
}

// isLineupAlly 判断单位是否属于我方（英雄或其出战灵兽）。
// 敌方/法宝不参与阵法加成。
func (fs *BattleState) isLineupAlly(fid int32) bool {
	if fs == nil || fid <= 0 {
		return false
	}
	if fs.playerOfFID(fid) != nil {
		return true
	}
	if fs.summonByID(fid) != nil {
		if uid, ok := fs.ownerOfFID(fid); ok && fs.Players[uid] != nil {
			return true
		}
	}
	return false
}

// unitAlive 判断阵眼占用者是否还活着：阵眼成员/灵兽死亡后该眼加成失效。
// Ctx 未就绪（手工构图测试）时按存活处理，保证非战斗场景不吞加成。
func (fs *BattleState) unitAlive(fid int32) bool {
	if fs == nil || fid <= 0 {
		return false
	}
	if fs.Ctx == nil {
		return true
	}
	hp, _, ok := fs.Ctx.HPInfoOf(fid)
	if !ok {
		return true
	}
	return hp > 0
}

// lineupBonus 单属性加成：遍历在场阵眼，属性键匹配且占用者存活才累加。
// 返回 has=false 表示本次没有阵法加成（Attr 据此保持「键缺失」语义）。
func (fs *BattleState) lineupBonus(fid int32, key string) (uint64, bool) {
	if fs == nil || fs.LineupID == 0 || len(fs.LineupEyes) == 0 || key == "" {
		return 0, false
	}
	if !fs.isLineupAlly(fid) {
		return 0, false
	}
	var sum int64
	has := false
	for order, occ := range fs.LineupEyes {
		attr, val, ok := LineupEyeBonus(fs.LineupID, order, fs.LineupLevel)
		if !ok || attr != key || val <= 0 {
			continue
		}
		if !fs.unitAlive(occ) {
			continue
		}
		sum += val
		has = true
	}
	if !has {
		return 0, false
	}
	if sum < 0 {
		sum = 0
	}
	return uint64(sum), true
}

// lineupBonusMap 整套阵法加成（Attrs() 全量查询用，键为服务端属性键）。
func (fs *BattleState) lineupBonusMap(fid int32) map[string]uint64 {
	if fs == nil || fs.LineupID == 0 || len(fs.LineupEyes) == 0 {
		return nil
	}
	if !fs.isLineupAlly(fid) {
		return nil
	}
	out := make(map[string]uint64, 8)
	for order, occ := range fs.LineupEyes {
		attr, val, ok := LineupEyeBonus(fs.LineupID, order, fs.LineupLevel)
		if !ok || attr == "" || val <= 0 {
			continue
		}
		if !fs.unitAlive(occ) {
			continue
		}
		out[attr] += uint64(val)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
