package handlers

import (
	"log"

	"fs2server"
)

// handlers/shajie_disguise.go —— 杀劫副本乔装变身（设计方案 §5.3）。
//
// 权威口径：任务链里「点击白眼娘让杨戬乔装」→ 把刑场官兵吓回城内或赶出法场。
// 客户端**没有**场景内改外形的专用 S2C，只能 del_char(41) + add_player(17) 换
// icon 重建同一 id；该行为属 C++ 实现，能否重建需真机验证。因此：
//
//   - 逻辑层乔装（PlayerState.ShajieDisguise）始终生效，是驱赶官兵的权威前置；
//   - 外形重建由数据字段 shajie_flow_data.json 的 disguise.rebuild 控制，
//     真机验证不通过时置 false 即降级，Go 侧零改动；
//   - 解除乔装由数据字段 undisguise 驱动（「取消变身」节点），退本也一并解除。
//
// 数据驱动：本文件不写死任何副本名与任务 id。

// actorOf 取 uid 的在线 actor（handlers 只能经 TeamManager.World 拿）。
func (f *ShajieFlow) actorOf(uid uint32) *fs2server.PlayerActor {
	if f == nil || f.TM == nil || f.TM.World == nil {
		return nil
	}
	return f.TM.World.ByUID(uid)
}

// applyDisguise 进入带 disguise 配置的节点时套用乔装（幂等：同 icon 不重复变身）。
func (f *ShajieFlow) applyDisguise(uid uint32, d *fs2server.ShajieFlowDisguise) {
	if f == nil || d == nil || d.Icon == 0 {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	changed := a.State.ShajieDisguise != d.Icon
	if changed {
		fs2server.SetShajieDisguise(a.State, d.Icon)
		if d.Say != "" && f.Say != nil {
			// 389 npc_say 用玩家自己的实体 id 喊话：客户端没有别的系统提示通道。
			f.Say(uid, int32(uid), d.Say, 5)
		}
		f.persistState(uid)
	}
	// 外形重建：即使逻辑层已乔装（重登/重复进入导致 icon 相同而提前返回），
	// 只要本局还没重建过就补一次——否则 rebuild 开关永远打不开。
	if d.Rebuild && f.RebuildPlayer != nil {
		f.mu.Lock()
		rebuilt := f.stageDisguiseRebuilt[uid]
		f.mu.Unlock()
		if !rebuilt {
			f.RebuildPlayer(uid, d.Icon)
			f.mu.Lock()
			if f.stageDisguiseRebuilt == nil {
				f.stageDisguiseRebuilt = map[uint32]bool{}
			}
			f.stageDisguiseRebuilt[uid] = true
			f.mu.Unlock()
		}
	}
	f.persistState(uid)
	log.Printf("shajie_disguise: 套用乔装 uid=%d icon=%d rebuild=%v changed=%v", uid, d.Icon, d.Rebuild, changed)
}

// clearDisguise 解除乔装（「取消变身」节点 / 退本）。重建过外形的按原 icon 还原。
func (f *ShajieFlow) clearDisguise(uid uint32) {
	if f == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil || a.State.ShajieDisguise == 0 {
		return
	}
	fs2server.SetShajieDisguise(a.State, 0)
	f.mu.Lock()
	rebuilt := f.stageDisguiseRebuilt[uid]
	delete(f.stageDisguiseRebuilt, uid)
	f.mu.Unlock()
	if rebuilt && f.RebuildPlayer != nil {
		f.RebuildPlayer(uid, a.State.Icon)
	}
	f.persistState(uid)
	log.Printf("shajie_disguise: 解除乔装 uid=%d 还原外形=%v", uid, rebuilt)
}

// isDisguised 是否处于乔装状态（驱赶官兵的前置条件）。
func (f *ShajieFlow) isDisguised(uid uint32) bool {
	a := f.actorOf(uid)
	return a != nil && a.State != nil && a.State.ShajieDisguise != 0
}
