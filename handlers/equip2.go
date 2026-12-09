package handlers

// handlers/equip2.go —— 新版装备（equip_version=2）的 383 穿戴分支与
// 1634-1667 协议族。
//
// 建立依据：
//   - 客户端 module/equip2/rpc_impl（rpc.cfg 6542-6668）；
//   - 客户端 net/new_equip.lua.dec 的回包消费逻辑；
//   - 服务端规则表 embed/data/equip_rules.json 与静态配置 info_newequip_*。
//
// 所有 handler 由 server.DispatchMsg 投递到玩家 actor goroutine 执行，
// 因此可直接读写 a.State；数值/文案/组 id 全部来自 fs2server 的查表函数。

import (
	"log"
	"sort"

	"fs2server"
	"fs2server/proto"
)

const (
	fnClientEquip2GroupCurrent   = "rpc_client_equip2_group_current"
	fnClientEquip2GroupList      = "rpc_client_equip2_group_list"
	fnClientEquip2GroupRename    = "rpc_client_equip2_group_rename"
	fnClientEquip2Info           = "rpc_client_equip2_info"
	fnClientEquip2Last           = "rpc_client_equip2_last"
	fnClientEquip2Unwield        = "rpc_client_equip2_unwield"
	fnClientEquip2Wield          = "rpc_client_equip2_wield"
	fnClientEquip2GroupEquipList = "rpc_client_group_equip2_list"

	fnServerEquip2GroupCurrent   = "rpc_server_equip2_group_current"
	fnServerEquip2GroupRename    = "rpc_server_equip2_group_rename"
	fnServerEquip2Info           = "rpc_server_equip2_info"
	fnServerEquip2Last           = "rpc_server_equip2_last"
	fnServerEquip2Unwield        = "rpc_server_equip2_unwield"
	fnServerEquip2GroupEquipList = "rpc_server_group_equip2_list"
)

// ---- 打包辅助 ----

func equip2Map(inst fs2server.EquipInst) map[string]interface{} {
	return map[string]interface{}{
		"id":   int32(inst.ID),
		"type": inst.Type,
	}
}

func equip2InfoMap(inst fs2server.EquipInst) map[string]interface{} {
	var strAttrs, nextStrAttrs, orAttrs, nextOrAttrs []fs2server.EquipAttrPair
	if cfg, ok := fs2server.NewEquipConfigByKey(inst.Type); ok {
		strAttrs = fs2server.EquipStrengthenAttrs(cfg, inst.Strengthen)
		nextStrAttrs = fs2server.EquipStrengthenAttrs(cfg, inst.Strengthen+1)
		orAttrs = fs2server.EquipOrangeAttrs(cfg, inst.Orange)
		nextOrAttrs = fs2server.EquipOrangeAttrs(cfg, inst.Orange+1)
	}
	return map[string]interface{}{
		"id":            int32(inst.ID),
		"type":          inst.Type,
		"last":          inst.Last,
		"strengthen":    inst.Strengthen,
		"strattrs":      equip2AttrMaps(strAttrs),
		"next_strattrs": equip2AttrMaps(nextStrAttrs),
		"orange":        inst.Orange,
		"orattrs":       equip2AttrMaps(orAttrs),
		"next_orattrs":  equip2AttrMaps(nextOrAttrs),
	}
}

func equip2LastMap(inst fs2server.EquipInst) map[string]interface{} {
	return map[string]interface{}{
		"id":   int32(inst.ID),
		"last": inst.Last,
	}
}

func equip2GroupMap(id int32, name string) map[string]interface{} {
	return map[string]interface{}{"id": id, "name": name}
}

func equip2InstMaps(st *fs2server.PlayerState, ids []int32) []interface{} {
	out := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		inst, ok := st.EquipInstanceByID(uint32(id))
		if !ok {
			continue
		}
		out = append(out, equip2Map(inst))
	}
	return out
}

// ---- S2C 发送 ----

func sendEquip2(a *fs2server.PlayerActor, cfg *proto.RpcConfig, name string, values []interface{}) {
	if cfg == nil {
		return
	}
	fi := cfg.ByName(name)
	if fi == nil {
		log.Printf("equip2: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, cfg, fi.ID, values); err != nil {
		log.Printf("equip2: 发送 %s 失败: %v", name, err)
	}
}

func sendEquip2Current(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	sendEquip2(a, cfg, fnClientEquip2GroupCurrent, []interface{}{st.EquipCurrentGroup})
}

func sendEquip2GroupList(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	ids := st.EquipGroupsSorted()
	list := make([]interface{}, 0, len(ids))
	for _, gid := range ids {
		list = append(list, equip2GroupMap(gid, st.EquipGroupName(gid)))
	}
	sendEquip2(a, cfg, fnClientEquip2GroupList, []interface{}{list})
}

func sendEquip2Rename(a *fs2server.PlayerActor, cfg *proto.RpcConfig, gid int32, name string) {
	sendEquip2(a, cfg, fnClientEquip2GroupRename, []interface{}{gid, name})
}

func sendEquip2Info(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, ids []int32) {
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		inst, ok := st.EquipInstanceByID(uint32(id))
		if !ok {
			continue
		}
		list = append(list, equip2InfoMap(inst))
	}
	sendEquip2(a, cfg, fnClientEquip2Info, []interface{}{list})
}

func sendEquip2Last(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, ids []int32) {
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		inst, ok := st.EquipInstanceByID(uint32(id))
		if !ok {
			continue
		}
		list = append(list, equip2LastMap(inst))
	}
	sendEquip2(a, cfg, fnClientEquip2Last, []interface{}{list})
}

func sendEquip2Unwield(a *fs2server.PlayerActor, cfg *proto.RpcConfig, gid int32, ids []int32) {
	sendEquip2(a, cfg, fnClientEquip2Unwield, []interface{}{ids, gid})
}

func sendEquip2Wield(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, gid int32, ids []int32) {
	sendEquip2(a, cfg, fnClientEquip2Wield, []interface{}{gid, equip2InstMaps(st, ids)})
}

func sendEquip2GroupEquipList(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, gid int32) {
	sendEquip2(a, cfg, fnClientEquip2GroupEquipList,
		[]interface{}{gid, equip2InstMaps(st, int32IDs(st.EquipGroupInstances(gid)))})
}

// sendEquipInstanceAdd 以 365 把一件背包装备重建到客户端 item_mgr。
// iItemId 复用实例 id，cType 是 newequip key，数量恒为 1。
func sendEquipInstanceAdd(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, inst fs2server.EquipInst) {
	if inst.Bag <= 0 || inst.Pos <= 0 {
		return
	}
	fi := cfg.ByName("rpc_client_item_add")
	if fi == nil {
		return
	}
	_ = Send(a, cfg, fi.ID, []interface{}{
		map[string]interface{}{
			"posinfo": map[string]interface{}{"iBag": inst.Bag, "iPos": inst.Pos},
			"iteminfo": map[string]interface{}{
				"iItemId":   int32(inst.ID),
				"cType":     inst.Type,
				"iAmount":   int32(1),
				"iLockType": int32(0),
				"iOwner":    int32(st.UID),
			},
		},
	})
}

// sendItemDel 以 367 把物品从客户端背包移除（iItemId 全局唯一）。
func sendItemDel(a *fs2server.PlayerActor, cfg *proto.RpcConfig, id uint32) {
	if cfg == nil || id == 0 {
		return
	}
	if fi := cfg.ByName("rpc_client_item_del"); fi != nil {
		_ = Send(a, cfg, fi.ID, []interface{}{int32(id)})
	}
}

// sendEquipAttrs 按 495 重发全量属性（装备属性在 CharAttributes 输出层叠加）。
func sendEquipAttrs(a *fs2server.PlayerActor, st *fs2server.PlayerState) {
	if a == nil || a.Out == nil || st == nil {
		return
	}
	pkt := fs2server.BuildIAttribute(fs2server.CharAttributes(st))
	a.SendOut(pkt)
}

// ReplayEquipInstances 登录回放：把背包中的装备实例按 365 重建，并补 1634/1635。
// 栏位由 NormalizeBag 统一分配，这里只按栏位升序回放，不再清空/重排，
// 保证同一账号重复登录位置稳定，也不与 ReplayBag 回放的普通物品/宝石重叠。
func ReplayEquipInstances(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	ids := st.EquipBagInstances()
	sort.Slice(ids, func(i, j int) bool {
		a1, okA := st.EquipInstanceByID(ids[i])
		b1, okB := st.EquipInstanceByID(ids[j])
		if !okA || !okB {
			return ids[i] < ids[j]
		}
		if a1.Bag != b1.Bag {
			return a1.Bag < b1.Bag
		}
		if a1.Pos != b1.Pos {
			return a1.Pos < b1.Pos
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		inst, ok := st.EquipInstanceByID(id)
		if !ok {
			continue
		}
		sendEquipInstanceAdd(a, cfg, st, inst)
	}
	sendEquip2Current(a, cfg, st)
	sendEquip2GroupList(a, cfg, st)
}

// ---- 383 装备使用分支 ----

// TryWieldEquip 在 383 里优先匹配「背包中的新版装备实例」。
// 命中返回 true（无论成功与否），调用方不再走旧物品规则。
func TryWieldEquip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, itemID uint32) bool {
	if a == nil || a.State == nil || cfg == nil || itemID == 0 {
		return false
	}
	st := a.State
	if !st.EquipInBag(itemID) {
		return false
	}
	gid := st.EquipCurrentGroup
	replaced, usedGid, reason := st.WearEquipAuto(itemID, gid)
	if reason != "" {
		itemUseTip(a, cfg, fs2server.EquipMessage(reason))
		return true
	}
	inst, _ := st.EquipInstanceByID(itemID)
	// 方案 A：不同系别装备只放入对应系别组，不自动切换当前系别；提示玩家去对应页签查看。
	if usedGid != gid {
		itemUseTip(a, cfg, fs2server.EquipMessage("departmentRouted"))
	}

	// 顺序：1647 被替换 → 1651 新装备 → 365 被替换回包 → 495 属性。
	if len(replaced) > 0 {
		sendEquip2Unwield(a, cfg, usedGid, int32IDs(replaced))
	}
	sendEquip2Wield(a, cfg, st, usedGid, []int32{int32(itemID)})
	// 穿上后必须把该物品从客户端背包删除，否则包裹里仍显示。
	sendItemDel(a, cfg, itemID)
	for _, oldID := range replaced {
		if old, ok := st.EquipInstanceByID(oldID); ok {
			sendEquipInstanceAdd(a, cfg, st, old)
		}
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 穿戴 %d(%s) 请求组=%d 实际组=%d 替换=%v", st.UID, inst.ID, inst.Type, gid, usedGid, replaced)
	SaveAfter(a)
	return true
}

// ---- C2S handler ----

type equip2Handler struct {
	cfg *proto.RpcConfig
	fn  func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) (save bool)
}

func (h equip2Handler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.fn == nil || a == nil || a.State == nil {
		return
	}
	if h.fn(a.State, a, args, h.cfg) {
		SaveAfter(a)
	}
}

func equip2ArgInt32(args []interface{}, i int) (int32, bool) {
	return argInt32(args, i)
}

func equip2ArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

// equip2ArgIDs 解析 array<int32> 参数（UnpackCall 产出 []interface{}）。
func equip2ArgIDs(args []interface{}, i int) []int32 {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []int32:
		return v
	case []interface{}:
		out := make([]int32, 0, len(v))
		for _, item := range v {
			if n, ok := item.(int32); ok {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

func int32IDs(in []uint32) []int32 {
	out := make([]int32, len(in))
	for i, id := range in {
		out[i] = int32(id)
	}
	return out
}

// equipBagInstanceIDByType 返回背包中指定 newequip key 的最小实例 id。
func equipBagInstanceIDByType(st *fs2server.PlayerState, key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	for id, inst := range st.EquipInstances {
		if inst.Type != key || inst.Bag <= 0 {
			continue
		}
		if !found || id < best {
			best, found = id, true
		}
	}
	return best, found
}

// equipWornInstanceIDByType 返回指定组内指定 key 的最小实例 id。
func equipWornInstanceIDByType(st *fs2server.PlayerState, key string, gid int32) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	for id := range st.EquipGroups[gid] {
		inst, ok := st.EquipInstances[id]
		if !ok || inst.Type != key {
			continue
		}
		if !found || id < best {
			best, found = id, true
		}
	}
	return best, found
}

// equipAnyInstanceIDByType 返回任意状态（背包或穿戴）下指定 key 的最小实例 id。
func equipAnyInstanceIDByType(st *fs2server.PlayerState, key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	for id, inst := range st.EquipInstances {
		if inst.Type != key {
			continue
		}
		if !found || id < best {
			best, found = id, true
		}
	}
	return best, found
}

// resolveGemEquipInstanceID 旧宝石协议只带 equip key：
// 当前组穿戴 → 背包 → 其他组，各范围取最小实例 id。
func resolveGemEquipInstanceID(st *fs2server.PlayerState, key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	if id, ok := equipWornInstanceIDByType(st, key, st.EquipCurrentGroup); ok {
		return id, true
	}
	if id, ok := equipBagInstanceIDByType(st, key); ok {
		return id, true
	}
	return equipAnyInstanceIDByType(st, key)
}

// RegisterEquip2Handlers 注册 1634-1667 中 P1 需要的 C2S。
func RegisterEquip2Handlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("equip2: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}

		// 1658 当前组：校验后回 1634。
		reg(fnServerEquip2GroupCurrent, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
			gid, ok := equip2ArgInt32(args, 0)
			if !ok {
				return false
			}
			if !st.SetEquipCurrentGroup(gid) {
				itemUseTip(a, cfg, fs2server.EquipMessage("invalidGroup"))
				return false
			}
			sendEquip2Current(a, cfg, st)
			// 属性按「当前选择系别」的装备组计算：切组后立刻重发 495，
			// 避免客户端仍显示上一个系别的属性。
			sendEquipAttrs(a, st)
			// 联动切系：内置三系组（501/502/503）对应门派的三个职业，
			// 切换后同步 st.Depart，并补发 614 + 497 + 293，
			// 让主界面技能列表、战斗面板、快捷栏一起换。
			if rules := fs2server.EquipRulesTable(); rules != nil {
				start := rules.Groups.StartID
				if gid >= start && gid < start+rules.Groups.BuiltinCount {
					if dep, ok := fs2server.DepartForEquipGroup(st.School, int(gid-start)); ok {
						st.Depart = dep
						a.SendOut(fs2server.BuildGroupCurrentPacket(dep))
						for _, pkt := range fs2server.BuildSkillListPackets(fs2server.CastableSkillIDs(st)) {
							a.SendOut(pkt)
						}
					}
				}
			}
			return true
		})

	// 1659 改名：回 1636。
	reg(fnServerEquip2GroupRename, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		gid, ok := equip2ArgInt32(args, 0)
		if !ok {
			return false
		}
		name, ok := equip2ArgString(args, 1)
		if !ok || name == "" {
			return false
		}
		if !st.SetEquipGroupName(gid, name) {
			itemUseTip(a, cfg, fs2server.EquipMessage("invalidGroup"))
			return false
		}
		sendEquip2Rename(a, cfg, gid, name)
		return true
	})

	// 1660 详情：回 1637。
	reg(fnServerEquip2Info, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		ids := equip2ArgIDs(args, 0)
		if len(ids) == 0 {
			return false
		}
		sendEquip2Info(a, cfg, st, ids)
		return false
	})

	// 1661 耐久：回 1638。
	reg(fnServerEquip2Last, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		ids := equip2ArgIDs(args, 0)
		if len(ids) == 0 {
			return false
		}
		sendEquip2Last(a, cfg, st, ids)
		return false
	})

	// 1665 卸下：1647 → 365 → 495。
	reg(fnServerEquip2Unwield, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		ids := equip2ArgIDs(args, 0)
		gid, ok := equip2ArgInt32(args, 1)
		if !ok || len(ids) == 0 {
			return false
		}
		done := make([]int32, 0, len(ids))
		for _, id := range ids {
			if id <= 0 {
				continue
			}
			if reason := st.UnwieldEquip(uint32(id), gid); reason != "" {
				itemUseTip(a, cfg, fs2server.EquipMessage(reason))
				continue
			}
			done = append(done, id)
		}
		if len(done) == 0 {
			return false
		}
		sendEquip2Unwield(a, cfg, gid, done)
		for _, id := range done {
			if inst, ok := st.EquipInstanceByID(uint32(id)); ok {
				sendEquipInstanceAdd(a, cfg, st, inst)
			}
		}
		sendEquipAttrs(a, st)
		log.Printf("equip2: uid=%d 卸下 %v 组=%d", st.UID, done, gid)
		return true
	})

	// 1667 查询组内装备：回 1652。
	reg(fnServerEquip2GroupEquipList, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		gid, ok := equip2ArgInt32(args, 0)
		if !ok {
			return false
		}
		sendEquip2GroupEquipList(a, cfg, st, gid)
		return false
	})
}
