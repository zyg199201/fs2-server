package fs2server

import (
	worldcfg "fs2server/internal/world"

	fabaocfg "fs2server/internal/fabao"
)

// gift.go —— 法宝与飞行器的一次性补发（用户决策 C：只给现有账号补发，
// 新建角色建号时直接置 GiftDone=true，不再发放）。
//
// 放在 fs2server 根包而不是 handlers：登录链路（login.go 的 spawnActor）
// 需要直接调用，而根包不能反向 import handlers。

// EnsureFabaoGrant 给现有账号补发 info_fabao_config 里的全部法宝。
//
// 幂等：FabaoGiftDone 为 true 时直接返回；已拥有同 TypeID 的法宝跳过，
// 因此手动获得过某件法宝的玩家不会得到第二件。
// 返回 true 表示状态有变更，调用方需要落盘。
func EnsureFabaoGrant(st *PlayerState) bool {
	if st == nil || st.FabaoGiftDone {
		return false
	}
	cfgs := fabaocfg.FabaoConfigs()
	if len(cfgs) == 0 {
		return false
	}

	// 旧档法宝 Pos 可能是 0（NewFabaoInstance 不设位号）：先按列表顺序补齐，
	// 新法宝从最大位号之后继续分配，保证 10 件位号唯一。
	for i := range st.FabaoList {
		if st.FabaoList[i].Pos <= 0 {
			st.FabaoList[i].Pos = int32(i + 1)
		}
	}
	owned := make(map[uint32]bool, len(st.FabaoList))
	existing := make(map[uint32]*FabaoInstance, len(st.FabaoList))
	pos := int32(0)
	for i := range st.FabaoList {
		f := &st.FabaoList[i]
		owned[f.TypeID] = true
		existing[f.TypeID] = f
		if f.Pos > pos {
			pos = f.Pos
		}
	}
	// 老档默认法宝（Normalize 建出的 101）Name/Jingjie 为空，按配置补齐。
	for typeID, f := range existing {
		if cfg, ok := fabaocfg.FabaoConfigByTypeID(typeID); ok && f.Name == "" {
			f.Name = cfg.Name
		}
		if f.Jingjie == 0 {
			f.Jingjie = st.JIngjie
		}
	}

	for _, cfg := range cfgs {
		if owned[cfg.TypeID] {
			continue
		}
		pos++
		f := NewFabaoInstance(cfg.TypeID)
		// 客户端把 1098 的 fabao_id 同时当实例 id 与配置 iTypeid，
		// 新补发直接令 FabaoID == TypeID（RepairFabaoState 负责旧档同口径迁移）。
		f.FabaoID = cfg.TypeID
		f.Pos = pos
		f.Name = cfg.Name
		f.Jingjie = st.JIngjie
		// 客户端法宝面板有三个法阵位：先建空槽，避免 init 时缺 1097。
		f.Fazhen = []FazhenSlot{NewFazhenSlot(1), NewFazhenSlot(2), NewFazhenSlot(3)}
		st.FabaoList = append(st.FabaoList, f)
		owned[cfg.TypeID] = true
	}

	// 默认第 1 件参战（用户决策 A）；已有出战位不覆盖。
	if st.FightFabaoID == 0 && len(st.FabaoList) > 0 {
		st.FightFabaoID = st.FabaoList[0].FabaoID
	}
	st.FabaoGiftDone = true
	return true
}

// EnsureFlyGrant 给现有账号补发 info_fly_item 的全部飞行器。
//
// 只写 FlyTools（不进背包，用户决策 B）；Time 取当前秒。
// 幂等：FlyGiftDone 为 true 时直接返回；已拥有的同一 cType 跳过。
// 返回 true 表示状态有变更，调用方需要落盘。
func EnsureFlyGrant(st *PlayerState) bool {
	if st == nil || st.FlyGiftDone {
		return false
	}
	cfgs := worldcfg.FlyItemConfigs()
	if len(cfgs) == 0 {
		return false
	}

	owned := make(map[string]bool, len(st.FlyTools))
	for _, t := range st.FlyTools {
		owned[t.Type] = true
	}
	// 补发的坐骑是永久拥有：客户端 785 的 time 只在 != -1 时显示
	// 「有效期：…」（fly_panel.lua.dec:340），传当前秒会被误解为今天到期。
	for _, cfg := range cfgs {
		if owned[cfg.Type] || cfg.Type == "" {
			continue
		}
		st.FlyTools = append(st.FlyTools, FlyTool{Type: cfg.Type, Time: -1})
		owned[cfg.Type] = true
	}

	// 默认选中第一件；客户端 785 的 cur_tool 为空时会自己发 792 选第一件。
	if st.CurFlyTool == "" && len(st.FlyTools) > 0 {
		st.CurFlyTool = st.FlyTools[0].Type
	}
	st.FlyGiftDone = true
	return true
}
