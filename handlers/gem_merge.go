package handlers

// gem_merge.go —— 宝石合成 1140 / 矿石批量合成 1141。
//
// 规则全部来自 equip_rules.json 的 growth.gem.merge 与 info_gem_item：
//   - 同色同级 count 颗（6 级 countAtLevel6 颗）合成 1 颗高一级宝石；
//   - 矿石按 batchCount 颗合成 1 颗同级宝石；
//   - 铜钱按 cashByLevel[level-1]，批量按次数累加。
//
// cType 结构：宝石 BS1C0L0、矿石 BS0C0L0（C=颜色 1..7，L=等级 1..7）。
// 属性由「颜色前缀 + 等级」查配置，同色同级结果完全一致。

import (
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"strconv"

	"fs2server"
)

const (
	fnServerGemMerge       = "rpc_server_gem_merge"
	fnServerGemMergeAll    = "rpc_server_gem_merge_all"
	fnServerGemDisassemble = "rpc_server_gem_disassemble"
)

// gemMergeNeed 返回该等级合成需要的颗数。
func gemMergeNeed(m equipcfg.EquipGrowthGemMergeRules, level int32) int32 {
	if level == 6 && m.CountAtLevel6 >= 2 {
		return m.CountAtLevel6
	}
	return m.Count
}

// gemMergeCash 返回该等级单次合成的铜钱；配置越界返回 false。
func gemMergeCash(m equipcfg.EquipGrowthGemMergeRules, level int32) (int64, bool) {
	idx := int(level) - 1
	if idx < 0 || idx >= len(m.CashByLevel) {
		return 0, false
	}
	return m.CashByLevel[idx], true
}

// gemUpgradeType 宝石 cType 升一级：BS1C0L0 → BS1C0(L+1)0。
func gemUpgradeType(cType string, level int32) string {
	if len(cType) != 7 {
		return ""
	}
	return cType[:5] + strconv.Itoa(int(level+1)) + cType[6:]
}

// gemFromOreType 矿石 cType 换同级宝石：BS0C0L0 → BS1C0L0。
func gemFromOreType(cType string) string {
	if len(cType) != 7 || cType[2] != '0' {
		return ""
	}
	return cType[:2] + "1" + cType[3:]
}

// handleGemMerge 1140：单次合成宝石。
func handleGemMerge(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemMerge, args, 4, 4) {
		return false
	}
	if !allowDebounce(a, "gem.merge") {
		return true
	}
	rules := fs2server.EquipGrowthRulesTable()
	if rules == nil {
		return false
	}
	m := rules.Gem.Merge
	ids := make([]int32, 0, 3)
	for i := 0; i < 3; i++ {
		id, ok := guardInt32(a, fnServerGemMerge, args, i, 0, 2147483647)
		if !ok {
			return false
		}
		if id == 0 {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	lockID, ok := guardInt32(a, fnServerGemMerge, args, 3, 0, 2147483647)
	if !ok {
		return false
	}
	firstType, ok := GemItemByID(st, uint32(ids[0]))
	if !ok {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	first, ok := fs2server.EquipGemItem(firstType)
	if !ok || first.Gem != 1 || first.Level <= 0 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	if first.Level >= m.MaxLevel {
		equipGrowthTip(a, cfg, "gemMergeMax")
		return false
	}
	if int32(len(ids)) != gemMergeNeed(m, first.Level) {
		equipGrowthTip(a, cfg, "gemMergeCount")
		return false
	}
	seen := map[int32]bool{}
	tradeable := true
	for _, id := range ids {
		if seen[id] {
			equipGrowthTip(a, cfg, "gemMergeInvalid")
			return false
		}
		seen[id] = true
		cType, ok := GemItemByID(st, uint32(id))
		if !ok {
			equipGrowthTip(a, cfg, "gemMergeInvalid")
			return false
		}
		item, ok := fs2server.EquipGemItem(cType)
		if !ok || item.Gem != 1 {
			equipGrowthTip(a, cfg, "gemMergeInvalid")
			return false
		}
		if item.Color != first.Color {
			equipGrowthTip(a, cfg, "gemMergeColor")
			return false
		}
		if item.Level != first.Level {
			equipGrowthTip(a, cfg, "gemMergeLevel")
			return false
		}
		if !fs2server.GemTradeable(cType) {
			tradeable = false
		}
	}
	// 锁定合成：产物继承被锁定那颗宝石的实例属性（客户端文案：锁定后属性不变）。
	outAttr, hasAttr := fs2server.GemAttr{}, false
	if lockID > 0 && seen[lockID] {
		if attr, ok := st.GemAttrs[uint32(lockID)]; ok && attr.AttrID != "" {
			outAttr, hasAttr = attr, true
		}
	}
	cash, ok := gemMergeCash(m, first.Level)
	if !ok {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	if st.Cash < uint64(cash) {
		equipGrowthTip(a, cfg, "cashNotEnough")
		return false
	}
	target := gemUpgradeType(firstType, first.Level)
	if len(target) == 7 {
		if tradeable {
			target = target[:6] + "1"
		} else {
			target = target[:6] + "0"
		}
	}
	if prod, ok := fs2server.EquipGemItem(target); !ok || prod.Gem != 1 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	fs2server.DeductCash(st, uint64(cash))
	for _, id := range ids {
		ConsumeGemItem(a, cfg, uint32(id))
	}
	if hasAttr {
		if err := GrantGemItemWithAttr(a, cfg, target, outAttr); err != nil {
			log.Printf("gem_merge: uid=%d 发放产物 %s 失败: %v", st.UID, target, err)
		}
	} else if err := GrantGemItem(a, cfg, target, 1); err != nil {
		log.Printf("gem_merge: uid=%d 发放产物 %s 失败: %v", st.UID, target, err)
	}
	log.Printf("gem_merge: uid=%d 合成 %s x%d -> %s 花费=%d 锁定=%d", st.UID, firstType, len(ids), target, cash, lockID)
	return true
}

// handleGemMergeAll 1141：矿石批量合成同级宝石。
func handleGemMergeAll(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemMergeAll, args, 2, 2) {
		return false
	}
	if !allowDebounce(a, "gem.merge_all") {
		return true
	}
	rules := fs2server.EquipGrowthRulesTable()
	if rules == nil {
		return false
	}
	m := rules.Gem.Merge
	itemID, ok := guardInt32(a, fnServerGemMergeAll, args, 0, 1, 2147483647)
	if !ok {
		return false
	}
	count, ok := guardInt32(a, fnServerGemMergeAll, args, 1, 1, 2147483647)
	if !ok {
		return false
	}
	if _, isGem := GemItemByID(st, uint32(itemID)); isGem {
		equipGrowthTip(a, cfg, "gemMergeOreBatch")
		return false
	}
	cType, ok := gemTypeByItemID(st, uint32(itemID))
	if !ok {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	item, ok := fs2server.EquipGemItem(cType)
	if !ok || item.Gem != 0 || item.Level <= 0 {
		equipGrowthTip(a, cfg, "gemMergeOreBatch")
		return false
	}
	need := int64(m.BatchCount) * int64(count)
	if int64(st.Items[cType]) < need {
		equipGrowthTip(a, cfg, "gemMergeNotEnough")
		return false
	}
	cash, ok := gemMergeCash(m, item.Level)
	if !ok {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	total := cash * int64(count)
	if st.Cash < uint64(total) {
		equipGrowthTip(a, cfg, "cashNotEnough")
		return false
	}
	target := gemFromOreType(cType)
	if prod, ok := fs2server.EquipGemItem(target); !ok || prod.Gem != 1 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	if !consumeItemCount(a, cfg, cType, uint32(need)) {
		equipGrowthTip(a, cfg, "gemMergeNotEnough")
		return false
	}
	fs2server.DeductCash(st, uint64(total))
	if err := GrantGemItem(a, cfg, target, uint32(count)); err != nil {
		log.Printf("gem_merge: uid=%d 批量发放 %s x%d 失败: %v", st.UID, target, count, err)
	}
	log.Printf("gem_merge: uid=%d 批量合成 %s x%d -> %s x%d 花费=%d",
		st.UID, cType, need, target, count, total)
	return true
}

// handleGemDisassemble 1137：宝石拆解面板，按等级发结晶符文。
// 只接受 GemItems 中的宝石实例；矿石/堆叠物品由客户端筛选偏松，这里拒绝。
func handleGemDisassemble(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemDisassemble, args, 1, 1) {
		return false
	}
	if !allowDebounce(a, "gem.disassemble") {
		return true
	}
	instID, ok := guardInt32(a, fnServerGemDisassemble, args, 0, 1, 2147483647)
	if !ok {
		return false
	}
	st.NormalizeBag()
	slot, ref, found := bagCurrentRef(st, uint32(instID))
	if !found || ref.Kind != fs2server.BagRefGem {
		equipGrowthTip(a, cfg, "gemDisassembleInvalid")
		return false
	}
	if bagLocked(st, ref.InstID) {
		equipGrowthTip(a, cfg, "gemDisassembleInvalid")
		return false
	}
	if !decomposeGem(a, cfg, st, ref.InstID, ref.CType, slot) {
		equipGrowthTip(a, cfg, "gemDisassembleFull")
		return false
	}
	log.Printf("gem_disassemble: uid=%d 拆解 %s inst=%d", st.UID, ref.CType, ref.InstID)
	return true
}

// RegisterGemMergeHandlers 注册 1140 / 1141 / 1137。
func RegisterGemMergeHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("gem_merge: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}
	reg(fnServerGemMerge, handleGemMerge)
	reg(fnServerGemMergeAll, handleGemMergeAll)
	reg(fnServerGemDisassemble, handleGemDisassemble)
}
