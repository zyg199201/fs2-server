package fs2server

// fabao_state.go —— 法宝存档迁移与修复（幂等，每次登录执行）。
//
// 客户端 1098 把 fabao_id 同时当实例 id 与 iTypeid 查 data.fabao_config
//（net/fabao.lua.dec:13-18），因此服务端的实例 id 必须等于配置 TypeID。
// 旧档（Normalize/EnsureFabaoGrant 旧实现）用 1..N 自增 id，需要迁移：
//   - FabaoID = TypeID；
//   - 同一 TypeID 只保留第一件（去重）；
//   - Name 为空按配置补齐，Jingjie=0 用角色境界；
//   - 保证 1/2/3 三个法阵槽；
//   - 按保留顺序重排 Pos=1..N；
//   - FightFabaoID 按旧 id→新 id 映射改写（0 表示玩家主动取消出战，保持 0）。

import (
	fabaocfg "fs2server/internal/fabao"
	"sort"
)

// RepairFabaoState 修复法宝实例 id/名称/境界/法阵槽/位号与出战 id。
// 返回 true 表示存档有变更，调用方需要落盘。
func RepairFabaoState(st *PlayerState) bool {
	if st == nil {
		return false
	}
	changed := false

	kept := make([]FabaoInstance, 0, len(st.FabaoList))
	seen := make(map[uint32]bool, len(st.FabaoList))
	idMap := make(map[uint32]uint32, len(st.FabaoList))
	for i := range st.FabaoList {
		f := st.FabaoList[i]
		// 无效项（没有配置 id）直接丢弃。
		if f.TypeID == 0 {
			changed = true
			continue
		}
		// 同一配置 id 只保留第一件：客户端以 id 为键，重复会互相覆盖。
		if seen[f.TypeID] {
			changed = true
			continue
		}
		seen[f.TypeID] = true

		if f.FabaoID != 0 {
			idMap[f.FabaoID] = f.TypeID
		}
		if f.FabaoID != f.TypeID {
			f.FabaoID = f.TypeID
			changed = true
		}
		// Name 为空 = 建号/旧档生成的未初始化默认件：从配置补名称，
		// 并把境界对齐角色境界（NewFabaoInstance 的占位 1 不是真实境界）。
		nameFilled := false
		if cfg, ok := fabaocfg.FabaoConfigByTypeID(f.TypeID); ok && f.Name == "" {
			f.Name = cfg.Name
			nameFilled = true
			changed = true
		}
		if f.Jingjie == 0 || nameFilled {
			want := st.JIngjie
			if want == 0 {
				want = 1
			}
			if f.Jingjie != want {
				f.Jingjie = want
				changed = true
			}
		}
		if f.Props == nil {
			f.Props = map[int32]int32{}
			changed = true
		}
		if f.Grade == 0 {
			f.Grade = 1
			changed = true
		}
		if ensureFazhenSlots(&f) {
			changed = true
		}
		kept = append(kept, f)
	}
	if len(kept) != len(st.FabaoList) {
		changed = true
	}
	st.FabaoList = kept

	// 位号统一 1..N：客户端列表 insert_item(pos-1)，pos=0 会插到 -1 打断初始化。
	for i := range st.FabaoList {
		if want := int32(i + 1); st.FabaoList[i].Pos != want {
			st.FabaoList[i].Pos = want
			changed = true
		}
	}

	// 出战 id 重映射：0 是玩家主动取消出战，保持 0。
	if st.FightFabaoID != 0 {
		if newID, ok := idMap[st.FightFabaoID]; ok {
			if st.FightFabaoID != newID {
				st.FightFabaoID = newID
				changed = true
			}
		} else if len(st.FabaoList) > 0 {
			st.FightFabaoID = st.FabaoList[0].FabaoID
			changed = true
		} else {
			st.FightFabaoID = 0
			changed = true
		}
	}
	return changed
}

// ensureFazhenSlots 保证法宝带 1/2/3 三个法阵槽且 Props 可写，并按 Index 排序。
func ensureFazhenSlots(f *FabaoInstance) bool {
	changed := false
	if f.Fazhen == nil {
		f.Fazhen = []FazhenSlot{}
		changed = true
	}
	for _, idx := range []int32{1, 2, 3} {
		found := false
		for i := range f.Fazhen {
			if f.Fazhen[i].Index != idx {
				continue
			}
			found = true
			if f.Fazhen[i].Props == nil {
				f.Fazhen[i].Props = map[int32]int32{}
				changed = true
			}
		}
		if !found {
			f.Fazhen = append(f.Fazhen, NewFazhenSlot(idx))
			changed = true
		}
	}
	if changed {
		sort.SliceStable(f.Fazhen, func(i, j int) bool {
			return f.Fazhen[i].Index < f.Fazhen[j].Index
		})
	}
	return changed
}

// SetFightFabaoID 设置当前出战法宝实例 id（0 表示取消出战）。
func SetFightFabaoID(st *PlayerState, id uint32) {
	if st == nil {
		return
	}
	st.FightFabaoID = id
}
