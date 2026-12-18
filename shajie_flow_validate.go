package fs2server

// shajie_flow_validate.go —— 流程副本校验/加载/节点（由 shajie_flow_data.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
)

// validateShajieFlowCopy 在启动期拦下脏配置：节点缺 quest、kind 非法、
// interact_all 没有实体、reach 没有区域、实体 action 非法或 key 重复。
func validateShajieFlowCopy(c *ShajieFlowCopy) error {
	seen := map[string]bool{}
	for i, n := range c.Nodes {
		if n.Quest == "" {
			return fmt.Errorf("第 %d 个节点缺 quest", i+1)
		}
		if seen[n.Quest] {
			return fmt.Errorf("任务 %q 在同一副本重复出现", n.Quest)
		}
		seen[n.Quest] = true
		switch n.Kind {
		case ShajieNodeInteractAll:
			if len(n.Entities) == 0 {
				return fmt.Errorf("任务 %q 是 interact_all 但没有实体", n.Quest)
			}
			if len(n.Entities) > ShajieStageGroupMaxCount {
				return fmt.Errorf("任务 %q 实体数 %d 超过动态实体 id 段上限 %d", n.Quest, len(n.Entities), ShajieStageGroupMaxCount)
			}
			keys := map[string]bool{}
			hasDrive := false
			for _, e := range n.Entities {
				if e.Key == "" || e.Name == "" {
					return fmt.Errorf("任务 %q 有实体缺 key/name", n.Quest)
				}
				if keys[e.Key] {
					return fmt.Errorf("任务 %q 实体 key %q 重复", n.Quest, e.Key)
				}
				keys[e.Key] = true
				switch e.Action {
				case ShajieEntityTalk, ShajieEntityFight, ShajieEntityKill, ShajieEntityDrive, ShajieEntityTeleport:
				default:
					return fmt.Errorf("任务 %q 实体 %q 的 action=%q 非法", n.Quest, e.Key, e.Action)
				}
				// 传送阵必须有落点，否则点了没反应（玩家永远上不了城楼）。
				if e.Action == ShajieEntityTeleport {
					if e.TeleportTo == nil {
						return fmt.Errorf("任务 %q 实体 %q 是 teleport 但缺 teleport_to 落点", n.Quest, e.Key)
					}
					if e.TeleportTo.X < 0 || e.TeleportTo.X > 999 || e.TeleportTo.Y < 0 || e.TeleportTo.Y > 999 {
						return fmt.Errorf("任务 %q 实体 %q 的 teleport_to 坐标越界 (%d,%d)",
							n.Quest, e.Key, e.TeleportTo.X, e.TeleportTo.Y)
					}
				}
				if e.Action == ShajieEntityDrive {
					hasDrive = true
					if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
						return fmt.Errorf("任务 %q 实体 %q 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
					}
				}
			}
			// 驱赶必须先乔装（§5.5）：没有乔装配置的 drive 节点永远推不动，直接拦下。
			if hasDrive {
				if n.Disguise == nil || n.Disguise.Icon == 0 {
					return fmt.Errorf("任务 %q 含 drive 实体但缺 disguise 乔装配置（玩家永远赶不走官兵）", n.Quest)
				}
				if n.Zone == nil || n.Zone.Radius <= 0 {
					return fmt.Errorf("任务 %q 含 drive 实体但缺 zone 监斩区配置", n.Quest)
				}
				for _, e := range n.Entities {
					if e.Action != ShajieEntityDrive {
						continue
					}
					if !n.Zone.Contains(e.X, e.Y) {
						return fmt.Errorf("任务 %q 实体 %q (%d,%d) 不在监斩区 %q 内", n.Quest, e.Key, e.X, e.Y, n.Zone.Name)
					}
				}
			}
		case ShajieNodeReach:
			if n.Area == nil || n.Area.Radius <= 0 {
				return fmt.Errorf("任务 %q 是 reach 但缺区域或半径", n.Quest)
			}
			// reach 节点可以挂传送阵实体（通路，非完成条件）；其它 action 无意义，
			// 因为 reach 节点没有「处理完所有实体」这条完成路径。
			for _, e := range n.Entities {
				if e.Key == "" || e.Name == "" {
					return fmt.Errorf("任务 %q 有实体缺 key/name", n.Quest)
				}
				if e.Action != ShajieEntityTeleport {
					return fmt.Errorf("任务 %q 是 reach，其实体 %q 的 action=%q 只能为 teleport",
						n.Quest, e.Key, e.Action)
				}
				if e.TeleportTo == nil {
					return fmt.Errorf("任务 %q 实体 %q 是 teleport 但缺 teleport_to 落点", n.Quest, e.Key)
				}
				if e.TeleportTo.X < 0 || e.TeleportTo.X > 999 || e.TeleportTo.Y < 0 || e.TeleportTo.Y > 999 {
					return fmt.Errorf("任务 %q 实体 %q 的 teleport_to 坐标越界 (%d,%d)",
						n.Quest, e.Key, e.TeleportTo.X, e.TeleportTo.Y)
				}
			}
		case ShajieNodeItemUse:
			if err := validateShajieItemUse(n); err != nil {
				return err
			}
		case ShajieNodeBoss, ShajieNodeAuto:
		default:
			return fmt.Errorf("任务 %q 的 kind=%q 非法", n.Quest, n.Kind)
		}
		if n.Disguise != nil && n.Disguise.Icon == 0 {
			return fmt.Errorf("任务 %q 的 disguise 缺 icon", n.Quest)
		}
		if n.DefendWinTurns < 0 || n.GuardTimeoutSec < 0 {
			return fmt.Errorf("任务 %q 的 defend_win_turns/guard_timeout_sec 不能为负", n.Quest)
		}
		if n.GuardTimeoutSec > 0 && n.GuardFight == "" {
			return fmt.Errorf("任务 %q 配了 guard_timeout_sec 但缺 guard_fight 编成 key", n.Quest)
		}
		if err := validateShajieFlowPatrols(n); err != nil {
			return fmt.Errorf("任务 %q: %w", n.Quest, err)
		}
	}
	seenFight := map[string]bool{}
	for _, f := range c.Fights {
		if f.Quest == "" {
			return fmt.Errorf("战斗编成缺 quest")
		}
		if seenFight[f.Quest] {
			return fmt.Errorf("任务 %q 的战斗编成重复", f.Quest)
		}
		seenFight[f.Quest] = true
		if err := validateShajieFlowFight(f); err != nil {
			return fmt.Errorf("任务 %q 的战斗编成: %w", f.Quest, err)
		}
	}
	// guard_fight 引用存在性：超时守卫战指向不存在的编成会在超时瞬间打不出战斗。
	for _, n := range c.Nodes {
		if n.GuardTimeoutSec > 0 && !seenFight[n.GuardFight] {
			return fmt.Errorf("任务 %q 的 guard_fight=%q 无对应编成", n.Quest, n.GuardFight)
		}
		// patrol.fight 同理：撞见巡逻实体时按它取编成，缺编成会退回通用模板
		// （数值与机制全丢），必须在启动期拦下。
		for _, p := range n.Patrols {
			if p.Fight != "" && !seenFight[p.Fight] {
				return fmt.Errorf("任务 %q 巡逻实体 %q 的 fight=%q 无对应编成", n.Quest, p.Key, p.Fight)
			}
		}
	}
	// 坐标传送点（城门上下）：缺区域/落点会让玩家走到死点；unlock_after 必须是
	// 本副本的任务 id，否则永远不解锁（传送阵永远不生效）。
	for _, p := range c.Portals {
		if p.Name == "" {
			return fmt.Errorf("传送点缺 name")
		}
		if p.From == nil || p.From.Radius <= 0 {
			return fmt.Errorf("传送点 %q 缺触发区域或半径", p.Name)
		}
		if p.From.X < 0 || p.From.X > 999 || p.From.Y < 0 || p.From.Y > 999 {
			return fmt.Errorf("传送点 %q 的触发区域坐标越界 (%d,%d)", p.Name, p.From.X, p.From.Y)
		}
		if p.To == nil {
			return fmt.Errorf("传送点 %q 缺落点", p.Name)
		}
		if p.To.X < 0 || p.To.X > 999 || p.To.Y < 0 || p.To.Y > 999 {
			return fmt.Errorf("传送点 %q 的落点坐标越界 (%d,%d)", p.Name, p.To.X, p.To.Y)
		}
		if p.UnlockAfter != "" && !seen[p.UnlockAfter] {
			return fmt.Errorf("传送点 %q 的 unlock_after=%q 不是本副本的任务 id", p.Name, p.UnlockAfter)
		}
		if p.StaySec < 0 {
			return fmt.Errorf("传送点 %q 的 stay_sec 不能为负 (%d)", p.Name, p.StaySec)
		}
	}
	return nil
}

// validateShajieItemUse 校验 item_use 节点配置。
//
// 拦下的都是「玩家会卡在节点里出不来」或「判定会误命中」的脏配置：
//   - 缺道具配置 / 缺作用点 / 容差非正 → 383 永远无法推进；
//   - 同节点内作用点间隔 < 2×tolerance → 就近匹配歧义，会挖错点；
//   - 坐标越界 → 玩家永远走不到；
//   - 作用点 key 重复 → 计数错乱。
func validateShajieItemUse(n ShajieFlowNode) error {
	iu := n.ItemUse
	if iu == nil {
		return fmt.Errorf("任务 %q 是 item_use 但缺 item_use 配置", n.Quest)
	}
	if len(iu.Tools) == 0 {
		return fmt.Errorf("任务 %q 是 item_use 但没有道具组", n.Quest)
	}
	if iu.Count < 0 {
		return fmt.Errorf("任务 %q 的 item_use count 为负 (%d)", n.Quest, iu.Count)
	}
	// 作用点间隔只在**同一道具组内**校验：383 就近匹配是按工具组各自的作用点算的
	// （nearestPendingTarget 只看该工具的 targets），跨工具组之间不会误命中。
	seenKey := map[string]bool{}
	for _, t := range iu.Tools {
		if t.Item == "" {
			return fmt.Errorf("任务 %q 有工具缺 item 类型串", n.Quest)
		}
		if t.Tolerance <= 0 {
			return fmt.Errorf("任务 %q 工具 %q 的 tolerance 必须为正 (=%d)", n.Quest, t.Item, t.Tolerance)
		}
		if len(t.Targets) == 0 {
			return fmt.Errorf("任务 %q 工具 %q 没有作用点", n.Quest, t.Item)
		}
		switch t.OnUse {
		case "", "pearl", "bud", "drive":
		default:
			return fmt.Errorf("任务 %q 工具 %q 的 on_use=%q 非法", n.Quest, t.Item, t.OnUse)
		}
		if t.BlindPatrols < 0 {
			return fmt.Errorf("任务 %q 工具 %q 的 blind_patrols 不能为负 (=%d)", n.Quest, t.Item, t.BlindPatrols)
		}
		if t.BlindPatrols > 0 && len(n.Patrols) == 0 {
			return fmt.Errorf("任务 %q 工具 %q 配了 blind_patrols 但本节点没有巡逻实体", n.Quest, t.Item)
		}
		for _, tg := range t.Targets {
			if tg.Key == "" {
				return fmt.Errorf("任务 %q 工具 %q 有作用点缺 key", n.Quest, t.Item)
			}
			if seenKey[tg.Key] {
				return fmt.Errorf("任务 %q 作用点 key %q 重复", n.Quest, tg.Key)
			}
			seenKey[tg.Key] = true
			if tg.X < 0 || tg.X > 999 || tg.Y < 0 || tg.Y > 999 {
				return fmt.Errorf("任务 %q 作用点 %q 坐标越界 (%d,%d)", n.Quest, tg.Key, tg.X, tg.Y)
			}
			switch tg.Grade {
			case "", ShajieTargetBig, ShajieTargetSmall:
			default:
				return fmt.Errorf("任务 %q 作用点 %q 的 grade=%q 非法", n.Quest, tg.Key, tg.Grade)
			}
		}
		// 就近匹配的歧义防线：同一工具组内任意两点间隔 ≥ 2×tolerance。
		for i := 0; i < len(t.Targets); i++ {
			for j := i + 1; j < len(t.Targets); j++ {
				a, b := t.Targets[i], t.Targets[j]
				d := maxInt32(absInt32(a.X-b.X), absInt32(a.Y-b.Y))
				need := 2 * t.Tolerance
				if d < need {
					return fmt.Errorf("任务 %q 作用点 %q 与 %q 间隔 %d 格 < %d（就近匹配会歧义）",
						n.Quest, a.Key, b.Key, d, need)
				}
			}
		}
	}
	if iu.Entry != nil {
		// Auto 入口是坐标触发，不生成实体，不需要 icon。
		if iu.Entry.Key == "" || (!iu.Entry.Auto && iu.Entry.Icon == 0) {
			return fmt.Errorf("任务 %q 的 item_use entry 缺 key 或 icon", n.Quest)
		}
		if iu.Entry.X < 0 || iu.Entry.X > 999 || iu.Entry.Y < 0 || iu.Entry.Y > 999 {
			return fmt.Errorf("任务 %q 的 item_use entry 坐标越界 (%d,%d)", n.Quest, iu.Entry.X, iu.Entry.Y)
		}
		for _, g := range iu.Entry.Grants {
			if g.Item == "" || g.Amount <= 0 {
				return fmt.Errorf("任务 %q 的 entry 发放非法 (%q×%d)", n.Quest, g.Item, g.Amount)
			}
		}
	}
	if iu.Exit != nil {
		if iu.Exit.Key == "" || iu.Exit.Icon == 0 {
			return fmt.Errorf("任务 %q 的 item_use exit 缺 key 或 icon", n.Quest)
		}
		if iu.Exit.X < 0 || iu.Exit.X > 999 || iu.Exit.Y < 0 || iu.Exit.Y > 999 {
			return fmt.Errorf("任务 %q 的 item_use exit 坐标越界 (%d,%d)", n.Quest, iu.Exit.X, iu.Exit.Y)
		}
	}
	for _, r := range iu.Repairers {
		if r.Key == "" || r.IntervalSec <= 0 {
			return fmt.Errorf("任务 %q 有修复者缺 key/interval_sec", n.Quest)
		}
		if r.X < 0 || r.X > 999 || r.Y < 0 || r.Y > 999 {
			return fmt.Errorf("任务 %q 修复者 %q 坐标越界 (%d,%d)", n.Quest, r.Key, r.X, r.Y)
		}
		if !hasToolItem(iu.Tools, r.TargetTool) {
			return fmt.Errorf("任务 %q 修复者 %q 的 target_tool=%q 不存在", n.Quest, r.Key, r.TargetTool)
		}
		if r.DisabledBy != "" && !seenKey[r.DisabledBy] {
			return fmt.Errorf("任务 %q 修复者 %q 的 disabled_by=%q 不是作用点 key", n.Quest, r.Key, r.DisabledBy)
		}
		if r.Icon < 0 {
			return fmt.Errorf("任务 %q 修复者 %q 的 icon 不能为负 (=%d)", n.Quest, r.Key, r.Icon)
		}
	}
	if iu.Countdown != nil {
		c := iu.Countdown
		if c.Sec <= 0 {
			return fmt.Errorf("任务 %q 的 countdown.sec 必须为正", n.Quest)
		}
		if c.Hostile.Name == "" || c.Hostile.Icon == 0 {
			return fmt.Errorf("任务 %q 的 countdown.hostile 缺 name/icon", n.Quest)
		}
	}
	if iu.RewardEntity != nil {
		e := iu.RewardEntity
		if e.Key == "" || e.Name == "" || e.Icon == 0 {
			return fmt.Errorf("任务 %q 的 reward_entity 缺 key/name/icon", n.Quest)
		}
		if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
			return fmt.Errorf("任务 %q 的 reward_entity 坐标越界 (%d,%d)", n.Quest, e.X, e.Y)
		}
		for _, g := range e.Grants {
			if g.Item == "" || g.Amount <= 0 {
				return fmt.Errorf("任务 %q 的 reward_entity 发放非法 (%q×%d)", n.Quest, g.Item, g.Amount)
			}
		}
	}
	for _, h := range iu.Hazards {
		if h.Key == "" {
			return fmt.Errorf("任务 %q 有危险区缺 key", n.Quest)
		}
		if h.Radius <= 0 {
			return fmt.Errorf("任务 %q 危险区 %q 的 radius 必须为正", n.Quest, h.Key)
		}
		if h.X < 0 || h.X > 999 || h.Y < 0 || h.Y > 999 {
			return fmt.Errorf("任务 %q 危险区 %q 坐标越界 (%d,%d)", n.Quest, h.Key, h.X, h.Y)
		}
	}
	for _, g := range iu.CompleteGrants {
		if g.Item == "" {
			return fmt.Errorf("任务 %q 有完成发放缺 item 类型串", n.Quest)
		}
		if g.Amount <= 0 {
			return fmt.Errorf("任务 %q 完成发放 %q 的 amount 必须为正 (=%d)", n.Quest, g.Item, g.Amount)
		}
	}
	for _, e := range iu.CompleteSpawn {
		if e.Key == "" || e.Name == "" {
			return fmt.Errorf("任务 %q 有完成刷出实体缺 key/name", n.Quest)
		}
		if e.Icon == 0 {
			return fmt.Errorf("任务 %q 完成刷出实体 %q 缺 icon", n.Quest, e.Key)
		}
		if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
			return fmt.Errorf("任务 %q 完成刷出实体 %q 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
		}
	}
	return nil
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// hasToolItem 判断工具组里是否存在指定道具类型。
func hasToolItem(tools []ShajieFlowTool, item string) bool {
	if item == "" {
		return false
	}
	for _, t := range tools {
		if t.Item == item {
			return true
		}
	}
	return false
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// validateShajieFlowPatrols 在启动期拦下脏巡逻配置：key 重复、缺路径/视野/速度、
// 路径点或工匠坐标越界、工匠缺修复时长。
func validateShajieFlowPatrols(n ShajieFlowNode) error {
	if len(n.Patrols) > ShajieStageGroupMaxCount {
		return fmt.Errorf("巡逻实体数 %d 超过动态实体 id 段上限 %d", len(n.Patrols), ShajieStageGroupMaxCount)
	}
	keys := map[string]bool{}
	for _, p := range n.Patrols {
		if p.Key == "" || p.Name == "" || p.Icon == 0 {
			return fmt.Errorf("巡逻实体缺 key/name/icon")
		}
		if keys[p.Key] {
			return fmt.Errorf("巡逻实体 key %q 重复", p.Key)
		}
		keys[p.Key] = true
		if p.Vision <= 0 || p.Speed <= 0 {
			return fmt.Errorf("巡逻实体 %q 的 vision/speed 必须为正", p.Key)
		}
		if len(p.Path) < 2 {
			return fmt.Errorf("巡逻实体 %q 的 path 至少要两个点", p.Key)
		}
		for _, pt := range p.Path {
			if pt.X < 0 || pt.X > 999 || pt.Y < 0 || pt.Y > 999 {
				return fmt.Errorf("巡逻实体 %q 的路径点越界 (%d,%d)", p.Key, pt.X, pt.Y)
			}
		}
		if p.Repairer == nil {
			continue
		}
		r := p.Repairer
		if r.Key == "" || r.Name == "" || r.Icon == 0 || r.RepairSec <= 0 {
			return fmt.Errorf("巡逻实体 %q 的工匠缺 key/name/icon/repair_sec", p.Key)
		}
		if r.X < 0 || r.X > 999 || r.Y < 0 || r.Y > 999 {
			return fmt.Errorf("巡逻实体 %q 的工匠坐标越界 (%d,%d)", p.Key, r.X, r.Y)
		}
	}
	return nil
}

// Contains 判断格坐标是否落在区域内（切比雪夫距离，与 reach 区域判定同口径）。
func (z *ShajieFlowZone) Contains(x, y int32) bool {
	if z == nil || z.Radius <= 0 {
		return false
	}
	dx, dy := x-z.X, y-z.Y
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	return dx <= z.Radius && dy <= z.Radius
}

// validateShajieFlowFight 在启动期拦下脏编成：缺单位、单位字段缺失、站位重复、
// HP 口径多写/漏写、比例单位没有 boss 基准、整场没有可击杀的敌方单位。
// validateSplitUnits 递归校验死亡分裂编成（支持小宝 → 小小宝的嵌套）：
// 每个单位必须有 name/shape/hp，order 全局唯一（客户端按 order 定位战斗格），
// 爆炸比例在 [0,1]，嵌套不超过 3 层（防止数据写环）。
func validateSplitUnits(parent string, splits []ShajieFlowSplitUnit, orders map[int32]bool, depth int) error {
	if depth > 3 {
		return fmt.Errorf("单位 %q 的分裂嵌套超过 3 层", parent)
	}
	for j, sp := range splits {
		if sp.Name == "" || sp.Shape == 0 || sp.HP <= 0 {
			return fmt.Errorf("单位 %q 的第 %d 个分裂单位缺 name/shape/hp", parent, j+1)
		}
		if sp.Order <= 0 || orders[sp.Order] {
			return fmt.Errorf("单位 %q 的分裂单位 %q order=%d 非法或与编成重复", parent, sp.Name, sp.Order)
		}
		orders[sp.Order] = true
		if sp.SplitBoomRatio < 0 || sp.SplitBoomRatio > 1 {
			return fmt.Errorf("分裂单位 %q 的 split_boom_ratio=%v 必须在 [0,1] 内", sp.Name, sp.SplitBoomRatio)
		}
		if err := validateSplitUnits(sp.Name, sp.Split, orders, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateShajieFlowFight(f ShajieFlowFight) error {
	if len(f.Units) == 0 {
		return fmt.Errorf("没有单位")
	}
	var seen []ShajieFlowUnit
	hasBoss, hasEnemy := false, false
	for i, u := range f.Units {
		if u.Name == "" || u.Shape == 0 {
			return fmt.Errorf("第 %d 个单位缺 name/shape", i+1)
		}
		if u.Order <= 0 {
			return fmt.Errorf("单位 %q 的 order=%d 非法", u.Name, u.Order)
		}
		// 站位号只需在「会同时出现」的单位间唯一：同一副本不同难度的器魂
		// 配置可以复用同一站位（它们不会同时上场）。
		for _, p := range seen {
			if p.Order == u.Order && difficultySetsOverlap(u.Difficulties, p.Difficulties) {
				return fmt.Errorf("单位 %q 的 order=%d 与 %q 重复（同难度会同时出现）", u.Name, u.Order, p.Name)
			}
		}
		seen = append(seen, u)
		switch u.Role {
		case ShajieUnitEnemy, ShajieUnitProtected:
		default:
			return fmt.Errorf("单位 %q 的 role=%q 非法", u.Name, u.Role)
		}
		if u.Role == ShajieUnitEnemy {
			hasEnemy = true
		}
		if u.Boss {
			hasBoss = true
		}
		src := 0
		if u.HP > 0 {
			src++
		}
		if len(u.HPByDifficulty) > 0 {
			src++
		}
		if u.HPRatioOfBoss > 0 {
			src++
		}
		if src != 1 {
			return fmt.Errorf("单位 %q 的 HP 口径必须恰好写一种（hp / hp_by_difficulty / hp_ratio_of_boss），实得 %d 种", u.Name, src)
		}
		if u.HPRatioOfBoss > 0 && u.Boss {
			return fmt.Errorf("单位 %q 不能既是 boss 又是按 boss 比例", u.Name)
		}
		if t := u.Transform; t != nil {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 transform 只能配在可击杀的敌方单位上", u.Name)
			}
			if t.ResID <= 0 {
				return fmt.Errorf("单位 %q 的 transform 缺 res_id", u.Name)
			}
			if t.HPRatio <= 0 || t.HPRatio > 1 {
				return fmt.Errorf("单位 %q 的 transform.hp_ratio=%v 必须在 (0,1] 内", u.Name, t.HPRatio)
			}
		}
		if u.Surrender {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 surrender 只能配在敌方单位上", u.Name)
			}
		}
		if u.SplitBoomRatio < 0 || u.SplitBoomRatio > 1 {
			return fmt.Errorf("单位 %q 的 split_boom_ratio=%v 必须在 [0,1] 内", u.Name, u.SplitBoomRatio)
		}
		if u.Invincible && u.Role != ShajieUnitEnemy {
			return fmt.Errorf("单位 %q 的 invincible 只能配在敌方单位上", u.Name)
		}
		if u.InvincibleWhile != "" {
			if u.Invincible {
				return fmt.Errorf("单位 %q 不能同时配 invincible 与 invincible_while", u.Name)
			}
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 invincible_while 只能配在敌方单位上", u.Name)
			}
			if u.InvincibleWhile == u.Name {
				return fmt.Errorf("单位 %q 的 invincible_while 不能指向自己", u.Name)
			}
			found := false
			for _, p := range f.Units {
				if p.Name == u.InvincibleWhile {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("单位 %q 的 invincible_while=%q 在本场编成里不存在", u.Name, u.InvincibleWhile)
			}
		}
		if de := u.DeathEnrage; de != nil {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 death_enrage 只能配在敌方单位上", u.Name)
			}
			switch de.Stat {
			case "atk", "def", "speed":
			default:
				return fmt.Errorf("单位 %q 的 death_enrage.stat=%q 只允许 atk/def/speed", u.Name, de.Stat)
			}
			if de.Value <= 0 || de.Value > 1 {
				return fmt.Errorf("单位 %q 的 death_enrage.value=%v 必须在 (0,1] 内", u.Name, de.Value)
			}
		}
		if err := validateSplitUnits(u.Name, u.Split, map[int32]bool{}, 1); err != nil {
			return err
		}
		// —— 临潼关机制字段 ——
		if u.ReviveTurns < 0 || u.ReviveTimes < 0 {
			return fmt.Errorf("单位 %q 的 revive_turns/revive_times 不能为负", u.Name)
		}
		if u.ReviveTurns > 0 && u.Role != ShajieUnitEnemy {
			return fmt.Errorf("单位 %q 的 revive_turns 只能配在敌方单位上", u.Name)
		}
		if u.SoulOnDeath > 0 && u.Role != ShajieUnitEnemy {
			return fmt.Errorf("单位 %q 的 soul_on_death 只能配在敌方单位上", u.Name)
		}
		// 定时孵化（冰冻岐山蛛卵）：配了回合数就必须有产出，否则玩家等三回合
		// 只看到卵纹丝不动，是最难查的那类「配置漏项」。
		if u.HatchTurns < 0 || u.HatchLimit < 0 {
			return fmt.Errorf("单位 %q 的 hatch_turns/hatch_limit 不能为负", u.Name)
		}
		if u.HatchTurns > 0 {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 hatch_turns 只能配在敌方单位上", u.Name)
			}
			if len(u.HatchUnits) == 0 {
				return fmt.Errorf("单位 %q 配了 hatch_turns 但没配 hatch_units", u.Name)
			}
			for i, hu := range u.HatchUnits {
				if hu.Name == "" || hu.Shape == 0 || hu.HP <= 0 {
					return fmt.Errorf("单位 %q 的 hatch_units 第 %d 个缺 name/shape/hp", u.Name, i+1)
				}
				if hu.Order < 7 || hu.Order > 36 {
					return fmt.Errorf("单位 %q 的 hatch_units 第 %d 个 order=%d 越界（有效段 7-36）",
						u.Name, i+1, hu.Order)
				}
			}
		}
		if s := u.Soul; s != nil {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 soul 只能配在敌方单位上", u.Name)
			}
			if s.Max <= 0 {
				return fmt.Errorf("单位 %q 的 soul.max 必须为正", u.Name)
			}
			if s.PerKill < 0 || s.PerTurns < 0 {
				return fmt.Errorf("单位 %q 的 soul.per_kill/per_turns 不能为负", u.Name)
			}
			if s.Start < 0 || s.Start > s.Max {
				return fmt.Errorf("单位 %q 的 soul.start=%d 越界（0..%d）", u.Name, s.Start, s.Max)
			}
			if s.AtkPerStack < 0 || s.AtkPerStack > 1 {
				return fmt.Errorf("单位 %q 的 soul.atk_per_stack=%v 必须在 [0,1] 内", u.Name, s.AtkPerStack)
			}
			if s.FeastHPRatio < 0 || s.FeastHPRatio > 1 {
				return fmt.Errorf("单位 %q 的 soul.feast_hp_ratio=%v 必须在 [0,1] 内", u.Name, s.FeastHPRatio)
			}
			if s.FeastHealPerStack < 0 || s.FeastHealPerStack > 1 {
				return fmt.Errorf("单位 %q 的 soul.feast_heal_per_stack=%v 必须在 [0,1] 内", u.Name, s.FeastHealPerStack)
			}
		}
		if u.FleeAtHPRatio < 0 || u.FleeAtHPRatio >= 1 {
			return fmt.Errorf("单位 %q 的 flee_at_hp=%v 必须在 (0,1) 内", u.Name, u.FleeAtHPRatio)
		}
		if u.FleeOnlyIfPeerAlive && u.FleeAtHPRatio <= 0 {
			return fmt.Errorf("单位 %q 配了 flee_only_if_peer_alive 但没配 flee_at_hp", u.Name)
		}
		if u.FleeBuffAtk < 0 || u.FleeBuffAtk > 1 || u.FleeBuffSpeed < 0 || u.FleeBuffSpeed > 1 {
			return fmt.Errorf("单位 %q 的 flee_buff_atk/flee_buff_speed 必须在 [0,1] 内", u.Name)
		}
		if u.PartyExtraFrom < 0 {
			return fmt.Errorf("单位 %q 的 party_extra_from 不能为负", u.Name)
		}
		for _, o := range u.PartyOrders {
			if o < 7 || o > 36 {
				return fmt.Errorf("单位 %q 的 party_orders 站位 %d 越界（有效段 7-36）", u.Name, o)
			}
		}
	}
	// 人数缩放的复制体站位不能和固定编成撞：撞了会顶掉别的单位。
	{
		used := map[int32]bool{}
		for _, u := range f.Units {
			used[u.Order] = true
		}
		for _, u := range f.Units {
			for _, o := range u.PartyOrders {
				if used[o] {
					return fmt.Errorf("单位 %q 的 party_orders 站位 %d 与固定编成重复", u.Name, o)
				}
				used[o] = true
			}
		}
	}
	// 阶段增援会与主编成同时上场：站位同样不能撞，否则后入场的单位会顶掉别人，
	// 客户端看到的是「增援来了但少了一个」，成就判定也会失真。
	phaseSeen := seen
	for pi, ph := range f.Phases {
		if ph.HPRatio <= 0 || ph.HPRatio >= 1 {
			return fmt.Errorf("阶段 %d 的 hp_ratio=%v 必须在 (0,1) 内", pi+1, ph.HPRatio)
		}
		for i, u := range ph.Spawn {
			if u.Name == "" || u.Shape == 0 {
				return fmt.Errorf("阶段 %d 第 %d 个增援缺 name/shape", pi+1, i+1)
			}
			if u.Order < 7 || u.Order > 36 {
				return fmt.Errorf("阶段 %d 增援 %q 的 order=%d 越界（有效段 7-36）", pi+1, u.Name, u.Order)
			}
			for _, p := range phaseSeen {
				if p.Order == u.Order && difficultySetsOverlap(u.Difficulties, p.Difficulties) {
					return fmt.Errorf("阶段 %d 增援 %q 的 order=%d 与 %q 重复（同难度会同时上场）", pi+1, u.Name, u.Order, p.Name)
				}
			}
			phaseSeen = append(phaseSeen, u)
			src := 0
			if u.HP > 0 {
				src++
			}
			if len(u.HPByDifficulty) > 0 {
				src++
			}
			if u.HPRatioOfBoss > 0 {
				src++
			}
			if src != 1 {
				return fmt.Errorf("阶段 %d 增援 %q 的 HP 口径必须恰好写一种，实得 %d 种", pi+1, u.Name, src)
			}
			if u.HPRatioOfBoss > 0 && !hasBoss {
				return fmt.Errorf("阶段 %d 增援 %q 按 boss 比例取 HP，但本场没有 boss 单位", pi+1, u.Name)
			}
		}
	}
	// 死亡刷怪（玲珑塔「桩碎刷宝剑」）：站位不能与同难度会同时上场的单位（含阶段
	// 增援、分裂单位）撞号，HP 只允许绝对值，且不允许再嵌套刷怪。
	{
		usedOrders := map[int32]bool{}
		for _, u := range phaseSeen {
			usedOrders[u.Order] = true
		}
		var markSplits func([]ShajieFlowSplitUnit)
		markSplits = func(list []ShajieFlowSplitUnit) {
			for _, sp := range list {
				usedOrders[sp.Order] = true
				markSplits(sp.Split)
			}
		}
		for _, u := range f.Units {
			markSplits(u.Split)
		}
		for _, u := range f.Units {
			for j, sp := range u.LinkDeathSpawn {
				if sp.Name == "" || sp.Shape == 0 {
					return fmt.Errorf("单位 %q 的死亡刷怪第 %d 个缺 name/shape", u.Name, j+1)
				}
				if sp.HP <= 0 && len(sp.HPByDifficulty) == 0 {
					return fmt.Errorf("单位 %q 的死亡刷怪 %q 必须写 hp 或 hp_by_difficulty", u.Name, sp.Name)
				}
				if sp.HPRatioOfBoss > 0 {
					return fmt.Errorf("单位 %q 的死亡刷怪 %q 不支持按 boss 比例取 HP", u.Name, sp.Name)
				}
				if sp.Order < 7 || sp.Order > 36 {
					return fmt.Errorf("单位 %q 的死亡刷怪 %q 的 order=%d 越界（有效段 7-36）", u.Name, sp.Name, sp.Order)
				}
				if usedOrders[sp.Order] {
					return fmt.Errorf("单位 %q 的死亡刷怪 %q 的 order=%d 与编成/阶段/分裂站位重复", u.Name, sp.Name, sp.Order)
				}
				usedOrders[sp.Order] = true
				if len(sp.LinkDeathSpawn) > 0 {
					return fmt.Errorf("单位 %q 的死亡刷怪 %q 不允许再配 link_death_spawn（只支持一层）", u.Name, sp.Name)
				}
			}
		}
	}
	if !hasEnemy {
		return fmt.Errorf("整场没有可击杀的敌方单位（玩家永远打不赢）")
	}
	for _, u := range f.Units {
		if u.HPRatioOfBoss > 0 && !hasBoss {
			return fmt.Errorf("单位 %q 按 boss 比例取 HP，但本场没有 boss 单位", u.Name)
		}
	}
	// 服输型主怪至多一只：两只要求击杀的判定会互相矛盾（都不要求击杀→谁全灭
	// 触发谁？语义不清）。
	surrenders := 0
	for _, u := range f.Units {
		if u.Surrender {
			surrenders++
		}
	}
	if surrenders > 1 {
		return fmt.Errorf("服输型（surrender）主怪至多一只，实得 %d 只", surrenders)
	}
	return nil
}

// difficultySetsOverlap 判断两个单位的难度集合是否有交集；空集合 = 全难度。
func difficultySetsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// Copy 按副本名取阶段流程；无数据返回 nil（不臆造）。
func (d *ShajieFlowDataFile) Copy(name string) *ShajieFlowCopy {
	if d == nil {
		return nil
	}
	return d.byName[name]
}

// Portals 按副本名取坐标传送点；无配置返回 nil（不影响正常流程）。
func (d *ShajieFlowDataFile) Portals(name string) []ShajieFlowPortal {
	c := d.Copy(name)
	if c == nil {
		return nil
	}
	return c.Portals
}

// Node 按副本名 + 任务 id 取节点配置与下标；找不到返回 (零值, -1, false)。
func (d *ShajieFlowDataFile) Node(name, questID string) (ShajieFlowNode, int, bool) {
	c := d.Copy(name)
	if c == nil || questID == "" {
		return ShajieFlowNode{}, -1, false
	}
	for i, n := range c.Nodes {
		if n.Quest == questID {
			return n, i, true
		}
	}
	return ShajieFlowNode{}, -1, false
}
