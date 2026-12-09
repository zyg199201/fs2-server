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
	"log"
	"strconv"

	"fs2server"
	"fs2server/proto"
)

const (
	fnServerGemMerge    = "rpc_server_gem_merge"
	fnServerGemMergeAll = "rpc_server_gem_merge_all"
)

// gemMergeNeed 返回该等级合成需要的颗数。
func gemMergeNeed(m fs2server.EquipGrowthGemMergeRules, level int32) int32 {
	if level == 6 && m.CountAtLevel6 >= 2 {
		return m.CountAtLevel6
	}
	return m.Count
}

// gemMergeCash 返回该等级单次合成的铜钱；配置越界返回 false。
func gemMergeCash(m fs2server.EquipGrowthGemMergeRules, level int32) (int64, bool) {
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
	rules := fs2server.EquipGrowthRulesTable()
	if rules == nil {
		return false
	}
	m := rules.Gem.Merge
	ids := make([]int32, 0, 3)
	for i := 0; i < 3; i++ {
		id, ok := equip2ArgInt32(args, i)
		if !ok || id <= 0 {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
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
	if prod, ok := fs2server.EquipGemItem(target); !ok || prod.Gem != 1 {
		equipGrowthTip(a, cfg, "gemMergeInvalid")
		return false
	}
	st.Cash -= uint64(cash)
	for _, id := range ids {
		ConsumeGemItem(a, cfg, uint32(id))
	}
	if err := GrantGemItem(a, cfg, target, 1); err != nil {
		log.Printf("gem_merge: uid=%d 发放产物 %s 失败: %v", st.UID, target, err)
	}
	log.Printf("gem_merge: uid=%d 合成 %s x%d -> %s 花费=%d", st.UID, firstType, len(ids), target, cash)
	return true
}

// handleGemMergeAll 1141：矿石批量合成同级宝石。
func handleGemMergeAll(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	rules := fs2server.EquipGrowthRulesTable()
	if rules == nil {
		return false
	}
	m := rules.Gem.Merge
	itemID, ok := equip2ArgInt32(args, 0)
	if !ok || itemID <= 0 {
		return false
	}
	count, ok := equip2ArgInt32(args, 1)
	if !ok || count <= 0 {
		equipGrowthTip(a, cfg, "gemMergeNotEnough")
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
	st.Cash -= uint64(total)
	if err := GrantGemItem(a, cfg, target, uint32(count)); err != nil {
		log.Printf("gem_merge: uid=%d 批量发放 %s x%d 失败: %v", st.UID, target, count, err)
	}
	log.Printf("gem_merge: uid=%d 批量合成 %s x%d -> %s x%d 花费=%d",
		st.UID, cType, need, target, count, total)
	return true
}

// RegisterGemMergeHandlers 注册 1140 / 1141。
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
}
