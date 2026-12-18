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
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"math/rand"
	"strconv"

	"fs2server"
	"fs2server/internal/validate"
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
// 统一委托权威入口 ConsumeItem：扣减顺序、366/367 同步与 BagStacks 权威更新
// 全部由 ConsumeItem 保证，避免"直接改 Items 后被 BagStacks 重算吞掉"的脱节。
func consumeItemCount(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, count uint32) bool {
	if count == 0 {
		return true
	}
	if err := ConsumeItem(a, cfg, cType, count); err != nil {
		return false
	}
	return true
}

func tipEquipLegacy(a *fs2server.PlayerActor, cfg *proto.RpcConfig, key string) {
	itemUseTip(a, cfg, fs2server.EquipMessage(key))
}

// ---- 631 查询强化次数 ----

func handleEquipStrengthenQuery(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipStrengthen, args, 1, 1) {
		return false
	}
	ids, ok := guardStringList(a, fnServerEquipStrengthen, args, 0, 64)
	if !ok {
		return false
	}
	for _, id := range ids {
		if id == "" || len(id) > 64 {
			reject(a, fnServerEquipStrengthen, "invalid equip key")
			return false
		}
	}
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		count := st.EquipStrengthen[id]
		if inst, ok := fs2server.LegacyPickInstByType(st, id); ok {
			count = fs2server.LegacyStrengthenCountOf(st, inst)
		}
		list = append(list, map[string]interface{}{
			"equip":      id,
			"strengthen": count,
		})
	}
	sendEquipStrengthen(a, cfg, list)
	return false
}

// ---- 630 强化一次 ----

func handleEquipStrengthen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipStrenghten, args, 3, 4) {
		return false
	}
	equipID, ok := guardString(a, fnServerEquipStrenghten, args, 0, 64, false)
	if !ok {
		return false
	}
	if _, ok := guardInt32(a, fnServerEquipStrenghten, args, 1, validate.MinInt32, validate.MaxInt32); !ok {
		return false
	}
	if _, ok := guardInt32(a, fnServerEquipStrenghten, args, 2, validate.MinInt32, validate.MaxInt32); !ok {
		return false
	}
	wantID := int32(0)
	if argLen(args) > 3 {
		if wantID, ok = guardInt32(a, fnServerEquipStrenghten, args, 3, 1, validate.MaxInt32); !ok {
			return false
		}
	}
	equipCfg, ok := fs2server.LegacyEquipConfigByKey(equipID)
	if !ok || !st.LegacyEquipOwned(equipID) {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return false
	}
	quality := equipID[:1]
	grow := fs2server.LegacyGrowByQuality(quality)
	jingjie := fs2server.LegacyJingjieByLevel(equipCfg.LevelLimit)
	maxCount := fs2server.LegacyMaxStrengthen(grow, jingjie)
	// 强化次数按实例记。第 4 个参数（可选）是实例 id：新版旧强化窗口会带上，
	// 服务端直接命中玩家点的那一件；老客户端不带就按型号猜（穿戴中 → 背包最前）。
	inst, instOK := fs2server.LegacyEquipInst{}, false
	if wantID > 0 {
		if v, ok := st.LegacyEquipInstanceByID(uint32(wantID)); ok && v.Type == equipID {
			inst, instOK = v, true
		}
	}
	if !instOK {
		inst, instOK = fs2server.LegacyPickInstByType(st, equipID)
	}
	strengthenKey := equipID
	count := st.EquipStrengthen[equipID]
	if instOK {
		strengthenKey = fs2server.LegacyInstKey(inst.ID)
		count = fs2server.LegacyStrengthenCountOf(st, inst)
	}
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
	fs2server.DeductCash(st, uint64(cashNeed))

	success := int32(rand.Intn(100)) < rate
	if success {
		count++
		st.EquipStrengthen[strengthenKey] = count
		// 活动面板「装备强化」每成功强化一次计 1 次。
		fs2server.ActivityProgress(st, fs2server.ActivityEquipStrengthen, 1)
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
	if !guardArgCount(a, fnServerMaterialDegrade, args, 2, 2) {
		return false
	}
	fromID, ok := guardString(a, fnServerMaterialDegrade, args, 0, 64, false)
	if !ok {
		return false
	}
	countFrom, ok := guardInt32(a, fnServerMaterialDegrade, args, 1, 1, 1000000)
	if !ok {
		return false
	}
	rules := equipcfg.EquipRulesTable()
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
	if !guardArgCount(a, fnServerMaterialUpgrade, args, 3, 3) {
		return false
	}
	fromID, ok := guardString(a, fnServerMaterialUpgrade, args, 0, 64, false)
	if !ok {
		return false
	}
	countFrom, ok := guardInt32(a, fnServerMaterialUpgrade, args, 1, 1, 1000000)
	if !ok {
		return false
	}
	toJingjie, ok := guardInt32(a, fnServerMaterialUpgrade, args, 2, 1, 99)
	if !ok {
		return false
	}
	rules := equipcfg.EquipRulesTable()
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

func equipBoxCost(rules *equipcfg.EquipRules, grow int32) (cash, yuanbao int64) {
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
	rules := equipcfg.EquipRulesTable()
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
	// 608 里列的已经是实际能开出的装备；这里再补一句说明，避免玩家看到
	// 「套装宝盒」却开出非套装件时以为出 bug。
	if fs2server.LegacyBoxFallback(box, candidates[0]) {
		tipEquipLegacy(a, cfg, "boxPartNoSet")
	}
	return true
}

func handleEquipOpen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipOpen, args, 3, 3) {
		return false
	}
	equipID, ok := guardString(a, fnServerEquipOpen, args, 0, 64, false)
	if !ok {
		return false
	}
	itemID, ok := guardInt32(a, fnServerEquipOpen, args, 1, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	useYuanbao, ok := guardInt32(a, fnServerEquipOpen, args, 2, 0, 1)
	if !ok {
		return false
	}
	cType := lookupItemType(st, itemID)
	box, boxOK := fs2server.LegacyBoxConfigByKey(cType)
	if !boxOK {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	// 宝盒一盒一件：开出一件后盒子即被消耗，玩家再点就要明确告诉他盒子用完了，
	// 而不是含糊的「没有这件装备」。
	if st.Items[cType] == 0 {
		tipEquipLegacy(a, cfg, "boxUsedUp")
		return false
	}
	if !containsEquipKey(fs2server.LegacyBoxCandidates(st, box), equipID) {
		tipEquipLegacy(a, cfg, "boxNoEquip")
		return false
	}
	// 事务预校验：装备 key 合法且背包有空位，避免"扣了钱没发货"与写空已开记录
	// （spec 4.2-1/5.1.3-1）。必须在写 EquipBoxOpened 之前。
	if _, isLegacy := fs2server.LegacyEquipConfigByKey(equipID); !isLegacy {
		tipEquipLegacy(a, cfg, "boxNoEquip")
		return false
	}
	if !st.HasFreeSlots(1) {
		tipEquipLegacy(a, cfg, "bagFull")
		return false
	}
	fs2server.EnsureEquipBoxOpened(st)
	opened := st.EquipBoxOpened[uint32(itemID)]
	if opened == nil {
		opened = map[string]bool{}
		st.EquipBoxOpened[uint32(itemID)] = opened
	}
	if opened[equipID] {
		tipEquipLegacy(a, cfg, "boxAlreadyOpened")
		return false
	}
	rules := equipcfg.EquipRulesTable()
	cash, yuanbao := equipBoxCost(rules, box.Grow)
	if useYuanbao == 1 && yuanbao >= 0 {
		if st.Yuanbao < uint64(yuanbao) {
			tipEquipLegacy(a, cfg, "cashNotEnough")
			return false
		}
	} else {
		if st.Cash < uint64(cash) {
			tipEquipLegacy(a, cfg, "cashNotEnough")
			return false
		}
	}
	// 宝盒是消耗品：info_equip_exchange_item 里 iMaxAmount=1（一盒一格、不可堆叠），
	// 开出一件就扣掉玩家右键的那个盒子。先扣盒再扣钱再发放，任一步失败都不留下净变化。
	// 精确到玩家点的实例（preferInstID=itemID），避免「点 A 格删 B 格」。
	if err := ConsumeItemPrefer(a, cfg, cType, 1, uint32(itemID)); err != nil {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	if useYuanbao == 1 && yuanbao >= 0 {
		fs2server.DeductYuanbao(st, uint64(yuanbao))
	} else {
		fs2server.DeductCash(st, uint64(cash))
	}
	if err := GrantShajieItem(a, cfg, equipID, 1); err != nil {
		// 发放兜底失败：全额退费 + 退回宝盒 + 不留下已开记录（保持净状态不变）。
		if useYuanbao == 1 && yuanbao >= 0 {
			fs2server.AddYuanbao(st, uint64(yuanbao))
		} else {
			fs2server.AddCash(st, uint64(cash))
		}
		if gerr := GrantShajieItem(a, cfg, cType, 1); gerr != nil {
			log.Printf("equip_legacy: uid=%d 开宝盒失败后退回 %s 也失败: %v", st.UID, cType, gerr)
		}
		if len(opened) == 0 {
			delete(st.EquipBoxOpened, uint32(itemID))
		}
		log.Printf("equip_legacy: uid=%d 开宝盒发放装备失败并已退费退盒 %s: %v", st.UID, equipID, err)
		return false
	}
	opened[equipID] = true
	// 盒子已被消耗，该实例的「已开清单」不再有意义，顺手清掉避免脏数据。
	delete(st.EquipBoxOpened, uint32(itemID))
	if fs2server.LegacyBoxFallback(box, equipID) {
		// 套装章只覆盖服装组，武器/披风/面甲/挂件/护腕 没有套装件：明确告诉玩家
		// 这件是按同品质装备发的，别以为是开错了。
		tipEquipLegacy(a, cfg, "boxPartNoSet")
	} else {
		tipEquipLegacy(a, cfg, "boxOpenSuccess")
	}
	log.Printf("equip_legacy: uid=%d 宝盒开启 box=%s equip=%s cash=%d yuanbao=%d useYuanbao=%d 已消耗宝盒1个",
		st.UID, cType, equipID, cash, yuanbao, useYuanbao)
	return true
}

func handleEquipSplit(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipSplit, args, 1, 1) {
		return false
	}
	if _, ok := guardInt32(a, fnServerEquipSplit, args, 0, 1, validate.MaxInt32); !ok {
		return false
	}
	// 2026-12-08 用户口径：移除拆解。祭炼材料改由沙界副本、承塔杀妖奖励产出。
	itemUseTip(a, cfg, "拆解功能已停用，祭炼材料可通过沙界副本或承塔杀妖获得")
	return false
}
