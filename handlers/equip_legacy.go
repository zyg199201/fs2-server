package handlers

// handlers/equip_legacy.go —— 旧装备系统（P7）协议。
//
// 已实现：
//   631 查询强化次数 → 609
//   630 强化一次     → 609 + 618 + 495
//   638 材料降级     → 618
//   639 材料升级     → 618
//   608 宝盒选择界面（383 使用 DH00xxx 时下发）
//   626 开盒         → 365/366
//   629 拆解         → 365/366 + 618
//   641 查询原始熔炼属性 → 610
//   628 熔炼         → 610 + 618
//   640 替换熔炼属性 → 607
//
// 强化材料来自 info_strengthen_material + info_strengthen_prior_s*；
// 宝盒费用/拆解奖励与熔炼属性池来自 equip_rules.json 的 legacy.box / legacy.refine
// （客户端没有这些数值，当前为可调占位，后续按真机数据调整）。
//
// 622 一键穿戴由客户端旧面板自行发 633；1035-1038 打造炉依赖客户端缺失的
// 打造任务模块，仍保留安全空实现。

import (
	"fmt"
	"log"
	"math/rand"
	"strconv"

	"fs2server"
	"fs2server/proto"
)

const (
	fnServerAutoEquip          = "rpc_server_auto_equip"
	fnServerEquipOpen          = "rpc_server_equip_open"
	fnServerEquipRonglian      = "rpc_server_equip_ronglian"
	fnServerEquipSplit         = "rpc_server_equip_split"
	fnServerEquipStrenghten    = "rpc_server_equip_strenghten"
	fnServerEquipStrengthen    = "rpc_server_equip_strengthen"
	fnServerMaterialDegrade    = "rpc_server_material_degrade"
	fnServerMaterialUpgrade    = "rpc_server_material_upgrade"
	fnServerReplaceEquipProp   = "rpc_server_replace_equip_prop"
	fnServerRequireEquipTempPr = "rpc_server_require_equip_temp_prop"
	fnServerEquipStoveDoAction = "rpc_server_equip_stove_do_action"

	fnClientEquipSelect     = "rpc_client_equip_select"
	fnClientEquipStrengthen = "rpc_client_equip_strengthen"
	fnClientMaterialCount   = "rpc_client_material_count"
	fnClientEquipTempProp   = "rpc_client_equip_temp_prop"
	fnClientEquipProp       = "rpc_client_equip_prop"
	fnClientEquipCloseStove = "rpc_client_equip_close_stove"

	fnServerEquipWield   = "rpc_server_equip_wield"   // 633
	fnServerEquipUnwield = "rpc_server_equip_unwield" // 632
	fnClientEquipWield   = "rpc_client_equip_wield"   // 612
	fnClientEquipUnwield = "rpc_client_equip_unwield" // 611
)

func equipLegacyArgStringSlice(args []interface{}, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{v}
	}
	return nil
}

func sendEquipStrengthen(a *fs2server.PlayerActor, cfg *proto.RpcConfig, pairs []interface{}) {
	sendEquip2(a, cfg, fnClientEquipStrengthen, []interface{}{pairs})
}

func sendMaterialCount(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, types []string) {
	seen := map[string]bool{}
	list := make([]interface{}, 0, len(types))
	for _, t := range types {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		list = append(list, map[string]interface{}{
			"material": t,
			"count":    int32(st.Items[t]),
		})
	}
	sendEquip2(a, cfg, fnClientMaterialCount, []interface{}{list})
}

// consumeItemCount 扣减指定数量的普通物品，并同步 366/367。
func consumeItemCount(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, count uint32) bool {
	st := a.State
	if count == 0 {
		return true
	}
	if st.Items[cType] < count {
		return false
	}
	st.Items[cType] -= count
	if st.Items[cType] == 0 {
		delete(st.Items, cType)
		if inst := st.ItemInst[cType]; inst != 0 {
			if fi := cfg.ByName("rpc_client_item_del"); fi != nil {
				_ = Send(a, cfg, fi.ID, []interface{}{int32(inst)})
			}
			delete(st.ItemInst, cType)
		}
		return true
	}
	if inst := st.ItemInst[cType]; inst != 0 {
		if fi := cfg.ByName("rpc_client_item_amount"); fi != nil {
			_ = Send(a, cfg, fi.ID, []interface{}{int32(inst), int32(st.Items[cType])})
		}
	}
	return true
}

func tipEquipLegacy(a *fs2server.PlayerActor, cfg *proto.RpcConfig, key string) {
	itemUseTip(a, cfg, fs2server.EquipMessage(key))
}

// ---- 631 查询强化次数 ----

func handleEquipStrengthenQuery(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	ids := equipLegacyArgStringSlice(args, 0)
	if len(ids) == 0 {
		return false
	}
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		list = append(list, map[string]interface{}{
			"equip":      id,
			"strengthen": st.EquipStrengthen[id],
		})
	}
	sendEquipStrengthen(a, cfg, list)
	return false
}

// ---- 630 强化一次 ----

func handleEquipStrengthen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	equipID, ok := equip2ArgString(args, 0)
	if !ok || equipID == "" {
		return false
	}
	equipCfg, ok := fs2server.LegacyEquipConfigByKey(equipID)
	if !ok || st.Items[equipID] == 0 {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	rules := fs2server.EquipRulesTable()
	if rules == nil {
		return false
	}
	quality := equipID[:1]
	grow := fs2server.LegacyGrowByQuality(quality)
	jingjie := fs2server.LegacyJingjieByLevel(equipCfg.LevelLimit)
	maxCount := fs2server.LegacyMaxStrengthen(grow, jingjie)
	count := st.EquipStrengthen[equipID]
	if maxCount <= 0 {
		tipEquipLegacy(a, cfg, "strengthenNoConfig")
		return false
	}
	if count >= maxCount {
		tipEquipLegacy(a, cfg, "strengthenMax")
		return false
	}
	expend, ok := fs2server.LegacyStrengthenExpendByKey(quality, jingjie, equipCfg.PlaceIndex, count+1)
	if !ok {
		tipEquipLegacy(a, cfg, "strengthenNoConfig")
		return false
	}

	lst := rules.Legacy.Strengthen
	if int(jingjie-1) >= len(lst.StoneCount) || int(grow-1) >= len(lst.StoneCount[jingjie-1]) {
		tipEquipLegacy(a, cfg, "strengthenNoConfig")
		return false
	}
	stoneNeed := lst.StoneCount[jingjie-1][grow-1]
	cashNeed := lst.Cash[jingjie-1][grow-1]

	// 强化材料按 info_strengthen_prior_s* 的五行优先级 + info_strengthen_material 查表。
	materialNeed := map[string]uint32{}
	materialOrder := make([]string, 0, 3)
	addMaterial := func(grade string, count int32) bool {
		if count <= 0 {
			return true
		}
		id, ok := fs2server.LegacyStrengthenMaterial(st.School, jingjie, equipID, grade)
		if !ok || id == "" {
			return false
		}
		if _, seen := materialNeed[id]; !seen {
			materialOrder = append(materialOrder, id)
		}
		materialNeed[id] += uint32(count)
		return true
	}
	if !addMaterial("lan", expend.Lan) || !addMaterial("lv", expend.Lv) || !addMaterial("zi", expend.Zi) {
		tipEquipLegacy(a, cfg, "strengthenNoConfig")
		return false
	}
	for _, id := range materialOrder {
		if st.Items[id] < materialNeed[id] {
			tipEquipLegacy(a, cfg, "materialNotEnough")
			sendMaterialCount(a, cfg, st, materialOrder)
			return false
		}
	}
	if stoneNeed > 0 && st.Items[lst.StoneType] < uint32(stoneNeed) {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		sendMaterialCount(a, cfg, st, []string{lst.StoneType})
		return false
	}
	if st.Cash < uint64(cashNeed) {
		tipEquipLegacy(a, cfg, "cashNotEnough")
		return false
	}

	// 成功率：基础 rate + 副材料加成，上限 100。
	rate := expend.Rate
	fuType := ""
	if int(grow-1) < len(lst.FuTypeByGrow) && int(jingjie-1) < len(lst.FuTypeByGrow[grow-1]) {
		fuType = lst.FuTypeByGrow[grow-1][jingjie-1]
	}
	fuUse := uint32(0)
	if fuType != "" {
		add := int32(lst.RateAddByGrow[grow-1])
		if add > 0 && rate < 100 {
			need := (100 - rate + add - 1) / add
			have := int32(st.Items[fuType])
			if have > need {
				have = need
			}
			if have > 0 {
				fuUse = uint32(have)
				rate += have * add
			}
		}
	}
	if rate > 100 {
		rate = 100
	}

	// 扣减：材料 → 副材料 → 相生石 → 铜钱。
	used := make([]string, 0, 4)
	for _, id := range materialOrder {
		if !consumeItemCount(a, cfg, id, materialNeed[id]) {
			return false
		}
		used = append(used, id)
	}
	if fuUse > 0 {
		if !consumeItemCount(a, cfg, fuType, fuUse) {
			return false
		}
		used = append(used, fuType)
	}
	if stoneNeed > 0 {
		if !consumeItemCount(a, cfg, lst.StoneType, uint32(stoneNeed)) {
			return false
		}
		used = append(used, lst.StoneType)
	}
	st.Cash -= uint64(cashNeed)

	success := int32(rand.Intn(100)) < rate
	if success {
		count++
		st.EquipStrengthen[equipID] = count
		// 活动面板「装备强化」每成功强化一次计 1 次。
		fs2server.AddActivityDaily(st, fs2server.ActivityEquipStrengthen, 1)
	}
	sendEquipStrengthen(a, cfg, []interface{}{map[string]interface{}{
		"equip":      equipID,
		"strengthen": count,
	}})
	sendMaterialCount(a, cfg, st, used)
	if cashNeed > 0 {
		sendEquipAttrs(a, st)
	}
	if success {
		tipEquipLegacy(a, cfg, "strengthenSuccess")
	} else {
		tipEquipLegacy(a, cfg, "strengthenFail")
	}
	log.Printf("equip_legacy: uid=%d 强化 %s %d→%d rate=%d cash=%d success=%v",
		st.UID, equipID, count-1, count, rate, cashNeed, success)
	return true
}

// ---- 638/639 材料转化 ----

// splitMaterialID 拆出 QC 材料的 前缀/境界/等级/类型。
func splitMaterialID(id string) (prefix, jingjie, level, typ string, ok bool) {
	if len(id) < 6 {
		return "", "", "", "", false
	}
	prefix = id[:len(id)-5]
	jingjie = id[len(id)-5 : len(id)-3]
	level = id[len(id)-3 : len(id)-2]
	typ = id[len(id)-2:]
	if _, err := strconv.Atoi(jingjie); err != nil {
		return "", "", "", "", false
	}
	lv, err := strconv.Atoi(level)
	if err != nil {
		return "", "", "", "", false
	}
	if _, err := strconv.Atoi(typ); err != nil {
		return "", "", "", "", false
	}
	if lv <= 0 {
		return "", "", "", "", false
	}
	return prefix, jingjie, level, typ, true
}

func handleMaterialDegrade(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	fromID, ok := equip2ArgString(args, 0)
	countFrom, ok2 := equip2ArgInt32(args, 1)
	if !ok || !ok2 || countFrom <= 0 {
		return false
	}
	rules := fs2server.EquipRulesTable()
	if rules == nil {
		return false
	}
	prefix, jingjie, level, typ, ok := splitMaterialID(fromID)
	if !ok {
		tipEquipLegacy(a, cfg, "materialInvalid")
		return false
	}
	lv, _ := strconv.Atoi(level)
	toID := prefix + jingjie + strconv.Itoa(lv-1) + typ
	if st.Items[fromID] < uint32(countFrom) {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		return false
	}
	out := uint32(int64(countFrom) * rules.Legacy.MaterialTransform.DegradeTo)
	if !consumeItemCount(a, cfg, fromID, uint32(countFrom)) {
		return false
	}
	if err := GrantShajieItem(a, cfg, toID, out); err != nil {
		log.Printf("equip_legacy: uid=%d 材料降级发放失败 %s: %v", st.UID, toID, err)
		return false
	}
	sendMaterialCount(a, cfg, st, []string{fromID, toID})
	log.Printf("equip_legacy: uid=%d 材料降级 %s x%d → %s x%d", st.UID, fromID, countFrom, toID, out)
	return true
}

func handleMaterialUpgrade(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	fromID, ok := equip2ArgString(args, 0)
	countFrom, ok2 := equip2ArgInt32(args, 1)
	toJingjie, ok3 := equip2ArgInt32(args, 2)
	if !ok || !ok2 || !ok3 || countFrom <= 0 {
		return false
	}
	rules := fs2server.EquipRulesTable()
	if rules == nil {
		return false
	}
	prefix, jingjie, level, typ, ok := splitMaterialID(fromID)
	if !ok {
		tipEquipLegacy(a, cfg, "materialInvalid")
		return false
	}
	fromJingjie, _ := strconv.Atoi(jingjie)
	diff := int(toJingjie) - fromJingjie
	if diff <= 0 {
		tipEquipLegacy(a, cfg, "materialInvalid")
		return false
	}
	ratio := int64(1)
	for i := 0; i < diff; i++ {
		ratio *= rules.Legacy.MaterialTransform.UpgradeBase
	}
	produced := int64(countFrom) / ratio
	if produced <= 0 {
		tipEquipLegacy(a, cfg, "materialInvalid")
		return false
	}
	toID := prefix + fmt.Sprintf("%02d", toJingjie) + level + typ
	if st.Items[fromID] < uint32(countFrom) {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		return false
	}
	if !consumeItemCount(a, cfg, fromID, uint32(countFrom)) {
		return false
	}
	if err := GrantShajieItem(a, cfg, toID, uint32(produced)); err != nil {
		log.Printf("equip_legacy: uid=%d 材料升级发放失败 %s: %v", st.UID, toID, err)
		return false
	}
	sendMaterialCount(a, cfg, st, []string{fromID, toID})
	log.Printf("equip_legacy: uid=%d 材料升级 %s x%d → %s x%d", st.UID, fromID, countFrom, toID, produced)
	return true
}

// ---- 626/629 旧宝盒 ----

func equipBoxCost(rules *fs2server.EquipRules, grow int32) (cash, yuanbao int64) {
	cash, yuanbao = 0, -1
	if rules == nil || grow <= 0 {
		return
	}
	idx := int(grow - 1)
	if idx < len(rules.Legacy.Box.CostCashByGrow) {
		cash = rules.Legacy.Box.CostCashByGrow[idx]
	}
	if idx < len(rules.Legacy.Box.CostYuanbaoByGrow) {
		yuanbao = rules.Legacy.Box.CostYuanbaoByGrow[idx]
	}
	return
}

func containsEquipKey(list []string, key string) bool {
	for _, item := range list {
		if item == key {
			return true
		}
	}
	return false
}

// TryEquipBoxSelect 处理 383 使用旧宝盒：下发 608 让客户端打开「装备宝鉴」界面。
// 返回 true 表示已经消费掉这次 383，不再走任务物品逻辑。
func TryEquipBoxSelect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, itemID int32) bool {
	if a == nil || a.State == nil || cfg == nil || itemID <= 0 {
		return false
	}
	st := a.State
	cType := lookupItemType(st, itemID)
	box, ok := fs2server.LegacyBoxConfigByKey(cType)
	if !ok {
		return false
	}
	candidates := fs2server.LegacyBoxCandidates(st, box)
	if len(candidates) == 0 {
		tipEquipLegacy(a, cfg, "boxNoEquip")
		return true
	}
	rules := fs2server.EquipRulesTable()
	cash, yuanbao := equipBoxCost(rules, box.Grow)
	opened := st.EquipBoxOpened[uint32(itemID)]
	list := make([]interface{}, 0, len(candidates))
	for _, key := range candidates {
		open := int32(0)
		if opened[key] {
			open = 1
		}
		list = append(list, map[string]interface{}{"equip": key, "open": open})
	}
	sendEquip2(a, cfg, fnClientEquipSelect, []interface{}{
		int32(cash), int32(yuanbao), list, itemID, cType,
	})
	return true
}

func handleEquipOpen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	equipID, ok := equip2ArgString(args, 0)
	itemID, ok2 := equip2ArgInt32(args, 1)
	useYuanbao, ok3 := equip2ArgInt32(args, 2)
	if !ok || !ok2 || !ok3 || equipID == "" {
		return false
	}
	cType := lookupItemType(st, itemID)
	box, boxOK := fs2server.LegacyBoxConfigByKey(cType)
	if !boxOK || st.Items[cType] == 0 {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	if !containsEquipKey(fs2server.LegacyBoxCandidates(st, box), equipID) {
		tipEquipLegacy(a, cfg, "boxNoEquip")
		return false
	}
	if st.EquipBoxOpened == nil {
		st.EquipBoxOpened = map[uint32]map[string]bool{}
	}
	opened := st.EquipBoxOpened[uint32(itemID)]
	if opened == nil {
		opened = map[string]bool{}
		st.EquipBoxOpened[uint32(itemID)] = opened
	}
	if opened[equipID] {
		tipEquipLegacy(a, cfg, "boxAlreadyOpened")
		return false
	}
	rules := fs2server.EquipRulesTable()
	cash, yuanbao := equipBoxCost(rules, box.Grow)
	if useYuanbao == 1 && yuanbao >= 0 {
		if st.Yuanbao < uint64(yuanbao) {
			tipEquipLegacy(a, cfg, "cashNotEnough")
			return false
		}
		st.Yuanbao -= uint64(yuanbao)
	} else {
		if st.Cash < uint64(cash) {
			tipEquipLegacy(a, cfg, "cashNotEnough")
			return false
		}
		st.Cash -= uint64(cash)
	}
	if err := GrantShajieItem(a, cfg, equipID, 1); err != nil {
		log.Printf("equip_legacy: uid=%d 开宝盒发放装备失败 %s: %v", st.UID, equipID, err)
		return false
	}
	opened[equipID] = true
	tipEquipLegacy(a, cfg, "boxOpenSuccess")
	log.Printf("equip_legacy: uid=%d 宝盒开启 box=%s equip=%s cash=%d yuanbao=%d useYuanbao=%d",
		st.UID, cType, equipID, cash, yuanbao, useYuanbao)
	return true
}

func handleEquipSplit(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	// 2026-12-08 用户口径：移除拆解。祭炼材料改由沙界副本、承塔杀妖奖励产出。
	itemUseTip(a, cfg, "拆解功能已停用，祭炼材料可通过沙界副本或承塔杀妖获得")
	return false
}

// ---- 628/640/641 熔炼属性 ----

func equipPropToWire(set fs2server.EquipPropSet) ([]interface{}, []interface{}) {
	fix := make([]interface{}, 0, len(set.Fix))
	for _, p := range set.Fix {
		fix = append(fix, map[string]interface{}{
			"key":   p.Key,
			"value": p.Value,
			"grow":  p.Grow,
		})
	}
	add := make([]interface{}, 0, len(set.Add))
	for _, s := range set.Add {
		add = append(add, s)
	}
	return fix, add
}

func sendEquipTempPropSet(a *fs2server.PlayerActor, cfg *proto.RpcConfig, equipID string, set fs2server.EquipPropSet, isOrg int32) {
	fix, add := equipPropToWire(set)
	sendEquip2(a, cfg, fnClientEquipTempProp, []interface{}{equipID, fix, add, isOrg})
}

func sendEquipPropSet(a *fs2server.PlayerActor, cfg *proto.RpcConfig, equipID string, set fs2server.EquipPropSet) {
	fix, add := equipPropToWire(set)
	sendEquip2(a, cfg, fnClientEquipProp, []interface{}{equipID, fix, add})
}

func ensureLegacyRefineMaps(st *fs2server.PlayerState) {
	if st.EquipProps == nil {
		st.EquipProps = map[string]fs2server.EquipPropSet{}
	}
	if st.EquipTempProps == nil {
		st.EquipTempProps = map[string]fs2server.EquipPropSet{}
	}
}

func generateRefineSet(rules *fs2server.EquipRules, prev fs2server.EquipPropSet, lock1, lock2 int32) fs2server.EquipPropSet {
	ref := rules.Legacy.Refine
	locked := map[int32]fs2server.EquipPropValue{}
	for _, idx := range []int32{lock1, lock2} {
		if idx > 0 && int(idx) <= len(prev.Fix) {
			locked[idx] = prev.Fix[idx-1]
		}
	}
	n := int(ref.AttrCountMin)
	if ref.AttrCountMax > ref.AttrCountMin {
		n += rand.Intn(int(ref.AttrCountMax-ref.AttrCountMin) + 1)
	}

	perm := rand.Perm(len(ref.AttrPool))
	poolPos := 0
	used := map[int32]bool{}
	out := make([]fs2server.EquipPropValue, 0, n)
	for pos := 1; pos <= n; pos++ {
		if v, ok := locked[int32(pos)]; ok {
			out = append(out, v)
			used[v.Key] = true
			continue
		}
		var pick *fs2server.EquipLegacyRefineAttr
		for poolPos < len(perm) {
			p := &ref.AttrPool[perm[poolPos]]
			poolPos++
			if !used[p.Key] {
				pick = p
				break
			}
		}
		if pick == nil {
			pick = &ref.AttrPool[perm[pos%len(perm)]]
		}
		used[pick.Key] = true
		value := pick.Min
		if pick.Max > pick.Min {
			value += rand.Int63n(pick.Max - pick.Min + 1)
		}
		out = append(out, fs2server.EquipPropValue{Key: pick.Key, Value: int32(value), Grow: pick.Grow})
	}
	// 锁定位置超出本次生成数量时补回，避免锁定属性被吞掉。
	for pos := len(out) + 1; pos <= len(prev.Fix); pos++ {
		if v, ok := locked[int32(pos)]; ok {
			out = append(out, v)
		}
	}
	return fs2server.EquipPropSet{Fix: out, Add: []string{}}
}

func ensureEquipProps(st *fs2server.PlayerState, equipID string, rules *fs2server.EquipRules) fs2server.EquipPropSet {
	ensureLegacyRefineMaps(st)
	if set, ok := st.EquipProps[equipID]; ok && len(set.Fix) > 0 {
		return set
	}
	set := generateRefineSet(rules, fs2server.EquipPropSet{}, -1, -1)
	st.EquipProps[equipID] = set
	return set
}

func handleRequireEquipTempProp(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	equipID, ok := equip2ArgString(args, 0)
	if !ok || equipID == "" {
		return false
	}
	rules := fs2server.EquipRulesTable()
	if rules == nil {
		return false
	}
	if st.Items[equipID] == 0 {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	set := ensureEquipProps(st, equipID, rules)
	sendEquipTempPropSet(a, cfg, equipID, set, 1)
	return true
}

func handleEquipRonglian(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	equipID, ok := equip2ArgString(args, 0)
	lock1, ok2 := equip2ArgInt32(args, 1)
	lock2, ok3 := equip2ArgInt32(args, 2)
	if !ok || !ok2 || !ok3 || equipID == "" {
		return false
	}
	equipCfg, ok := fs2server.LegacyEquipConfigByKey(equipID)
	if !ok || st.Items[equipID] == 0 {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	rules := fs2server.EquipRulesTable()
	if rules == nil {
		return false
	}
	ref := rules.Legacy.Refine
	locks := int32(0)
	for _, idx := range []int32{lock1, lock2} {
		if idx > 0 {
			locks++
		}
	}
	if locks > ref.MaxLock {
		tipEquipLegacy(a, cfg, "refineLockTooMany")
		return false
	}
	jingjie := fs2server.LegacyJingjieByLevel(equipCfg.LevelLimit)
	fragments := ref.FragmentByJingjie[strconv.Itoa(int(jingjie))]
	if len(fragments) == 0 {
		tipEquipLegacy(a, cfg, "legacyNotConfigured")
		return false
	}
	fragNeed := int64(1)
	if int(locks) < len(ref.LockExtra) {
		fragNeed += ref.LockExtra[locks]
	}
	fragID := ""
	for _, id := range fragments {
		if st.Items[id] >= uint32(fragNeed) {
			fragID = id
			break
		}
	}
	if fragID == "" {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		sendMaterialCount(a, cfg, st, append(fragments, ref.StoneType))
		return false
	}
	if ref.StoneCount > 0 && st.Items[ref.StoneType] < uint32(ref.StoneCount) {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		sendMaterialCount(a, cfg, st, []string{ref.StoneType})
		return false
	}
	if !consumeItemCount(a, cfg, fragID, uint32(fragNeed)) {
		return false
	}
	if ref.StoneCount > 0 && !consumeItemCount(a, cfg, ref.StoneType, uint32(ref.StoneCount)) {
		return false
	}

	prev := ensureEquipProps(st, equipID, rules)
	next := generateRefineSet(rules, prev, lock1, lock2)
	st.EquipTempProps[equipID] = next
	sendEquipTempPropSet(a, cfg, equipID, next, 0)
	sendMaterialCount(a, cfg, st, []string{fragID, ref.StoneType})
	tipEquipLegacy(a, cfg, "refineDone")
	log.Printf("equip_legacy: uid=%d 熔炼 equip=%s locks=%d frag=%s x%d stone=%d",
		st.UID, equipID, locks, fragID, fragNeed, ref.StoneCount)
	return true
}

func handleReplaceEquipProp(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	equipID, ok := equip2ArgString(args, 0)
	if !ok || equipID == "" {
		return false
	}
	ensureLegacyRefineMaps(st)
	temp, ok := st.EquipTempProps[equipID]
	if !ok || len(temp.Fix) == 0 {
		tipEquipLegacy(a, cfg, "refineNoTemp")
		return false
	}
	st.EquipProps[equipID] = temp
	delete(st.EquipTempProps, equipID)
	sendEquipPropSet(a, cfg, equipID, temp)
	tipEquipLegacy(a, cfg, "refineSuccess")
	return true
}

func closeStove(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	sendEquip2(a, cfg, fnClientEquipCloseStove, []interface{}{})
	return false
}

// ---- 632/633 旧版穿戴 ----

// handleLegacyEquipUnwield 632：旧面板按 equip key 卸下当前组装备。
func handleLegacyEquipUnwield(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	keys := equipLegacyArgStringSlice(args, 0)
	if len(keys) == 0 {
		return false
	}
	gid := st.EquipCurrentGroup
	success := make([]interface{}, 0, len(keys))
	done := make([]uint32, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		id, ok := equipWornInstanceIDByType(st, key, gid)
		if !ok {
			tipEquipLegacy(a, cfg, "notWorn")
			continue
		}
		if reason := st.UnwieldEquip(id, gid); reason != "" {
			tipEquipLegacy(a, cfg, reason)
			continue
		}
		success = append(success, key)
		done = append(done, id)
	}
	if len(success) == 0 {
		return false
	}
	sendEquip2(a, cfg, fnClientEquipUnwield, []interface{}{success})
	for _, id := range done {
		if inst, ok := st.EquipInstanceByID(id); ok {
			sendEquipInstanceAdd(a, cfg, st, inst)
		}
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧协议卸下 keys=%v 组=%d ids=%v", st.UID, success, gid, done)
	return true
}

// handleLegacyEquipWield 633：旧面板按 equip key 穿戴背包中的同 key 最小实例。
func handleLegacyEquipWield(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	keys := equipLegacyArgStringSlice(args, 0)
	if len(keys) == 0 {
		return false
	}
	gid := st.EquipCurrentGroup
	success := make([]interface{}, 0, len(keys))
	worn := make([]uint32, 0, len(keys))
	replaced := make([]uint32, 0)
	wornByGroup := map[int32][]uint32{}
	replacedByGroup := map[int32][]uint32{}
	routed := false
	for _, key := range keys {
		if key == "" {
			continue
		}
		id, ok := equipBagInstanceIDByType(st, key)
		if !ok {
			if _, exists := equipAnyInstanceIDByType(st, key); exists {
				tipEquipLegacy(a, cfg, "notInBag")
			} else {
				tipEquipLegacy(a, cfg, "equipNotOwned")
			}
			continue
		}
		oldIDs, usedGid, reason := st.WearEquipAuto(id, gid)
		if reason != "" {
			tipEquipLegacy(a, cfg, reason)
			continue
		}
		if usedGid != gid {
			routed = true
		}
		success = append(success, key)
		worn = append(worn, id)
		replaced = append(replaced, oldIDs...)
		wornByGroup[usedGid] = append(wornByGroup[usedGid], id)
		replacedByGroup[usedGid] = append(replacedByGroup[usedGid], oldIDs...)
	}
	if len(success) == 0 {
		return false
	}
	// 方案 A：跨系别装备归入对应系别组，当前系别不变，只提示玩家去对应页签查看。
	if routed {
		tipEquipLegacy(a, cfg, "departmentRouted")
	}
	sendEquip2(a, cfg, fnClientEquipWield, []interface{}{success})
	// 穿戴成功后从客户端背包删除对应物品。
	for _, id := range worn {
		sendItemDel(a, cfg, id)
	}
	// 同步新版装备组的穿戴/替换数据，保证切换到对应系别页签能直接看到装备。
	for usedGid, ids := range wornByGroup {
		if oldIDs := replacedByGroup[usedGid]; len(oldIDs) > 0 {
			sendEquip2(a, cfg, fnClientEquip2Unwield, []interface{}{int32IDs(oldIDs), usedGid})
		}
		sendEquip2Wield(a, cfg, st, usedGid, int32IDs(ids))
	}
	for _, id := range replaced {
		if inst, ok := st.EquipInstanceByID(id); ok {
			sendEquipInstanceAdd(a, cfg, st, inst)
		}
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧协议穿戴 keys=%v 请求组=%d 分组=%v 替换=%v", st.UID, success, gid, wornByGroup, replaced)
	return true
}

// RegisterLegacyEquipHandlers 注册 P7 旧装备协议。
func RegisterLegacyEquipHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("equip_legacy: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}

	reg(fnServerEquipStrengthen, handleEquipStrengthenQuery)
	reg(fnServerEquipStrenghten, handleEquipStrengthen)
	reg(fnServerMaterialDegrade, handleMaterialDegrade)
	reg(fnServerMaterialUpgrade, handleMaterialUpgrade)

	reg(fnServerEquipOpen, handleEquipOpen)
	reg(fnServerEquipSplit, handleEquipSplit)
	reg(fnServerEquipRonglian, handleEquipRonglian)
	reg(fnServerRequireEquipTempPr, handleRequireEquipTempProp)
	reg(fnServerReplaceEquipProp, handleReplaceEquipProp)

	// 632/633 旧版穿脱：仅做 key → 实例 id 翻译，复用新版穿戴/卸下逻辑。
	reg(fnServerEquipUnwield, handleLegacyEquipUnwield)
	reg(fnServerEquipWield, handleLegacyEquipWield)

	// 622 一键穿戴由客户端旧面板自行挑选装备并逐件发 633；
	// 新版面板不展示该按钮，这里保持无操作，避免重复穿戴。
	reg(fnServerAutoEquip, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		return false
	})
	// 1035-1038 打造炉依赖客户端缺失的打造任务模块，保留关炉空实现。
	reg(fnServerEquipStoveDoAction, closeStove)
}
