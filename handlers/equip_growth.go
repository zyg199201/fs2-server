package handlers

// handlers/equip_growth.go —— 新版装备成长（P3 强化 / P4 镶金 / P5 升阶 / P6 宝石）
// 的协议层：查询、执行、扣材料、回包与属性刷新。
//
// 数值与配置查询全部在 fs2server/equip_growth.go；本文件只负责：
//   1. 校验装备归属与成长上限；
//   2. 全量校验材料后一次性扣减；
//   3. 修改实例并发 495 属性；
//   4. 按 rpc.cfg 的字段顺序回包。

import (
	"fmt"
	"log"

	"fs2server"
	"fs2server/proto"
)

const (
	fnClientEquip2StrengthenNeed = "rpc_client_equip2_strengthen_need"
	fnClientEquip2Strengthen     = "rpc_client_equip2_strengthen"
	fnServerEquip2Strengthen     = "rpc_server_equip2_strengthen"
	fnServerEquip2DoStrengthen   = "rpc_server_equip2_do_strengthen"

	fnClientEquip2OrangeNeed = "rpc_client_equip2_orange_need"
	fnClientEquip2Orange     = "rpc_client_equip2_orange"
	fnServerEquip2Orange     = "rpc_server_equip2_orange"
	fnServerEquip2DoOrange   = "rpc_server_equip2_do_inset_orange"

	fnClientEquip2UpgradeNeed = "rpc_client_equip2_upgrade_need"
	fnClientEquip2Upgrade     = "rpc_client_equip2_upgrade"
	fnServerEquip2Upgrade     = "rpc_server_equip2_upgrade"
	fnServerEquip2DoUpgrade   = "rpc_server_equip2_do_upgrade"

	fnClientGem2HoleStat = "rpc_client_gem2_hole_stat"
	fnClientGem2Info     = "rpc_client_gem2_info"
	fnServerGem2Info     = "rpc_server_gem2_info"
	fnServerGem2Embody   = "rpc_server_gem2_embody"
	fnServerGem2Takedown = "rpc_server_gem2_takedown"

	fnServerGemEmbody   = "rpc_server_gem_embody"   // 1138
	fnServerGemTakedown = "rpc_server_gem_takedown" // 1149
)

// ---- 打包辅助 ----

func equip2AttrMaps(pairs []fs2server.EquipAttrPair) []interface{} {
	out := make([]interface{}, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, map[string]interface{}{
			"key": p.Key,
			"val": int32(p.Val),
		})
	}
	return out
}

func equip2NeedMaps(need map[string]int64) []interface{} {
	rows := fs2server.EquipGrowthFormatNeed(need)
	out := make([]interface{}, 0, len(rows))
	for _, row := range rows {
		cnt, _ := row[1].(int64)
		out = append(out, map[string]interface{}{
			"type": row[0].(string),
			"cnt":  int32(cnt),
		})
	}
	return out
}

func equipGrowthTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, key string) {
	itemUseTip(a, cfg, fs2server.EquipMessage(key))
}

// equipGrowthInstance 取当前玩家的装备实例与配置。
func equipGrowthInstance(st *fs2server.PlayerState, a *fs2server.PlayerActor,
	cfg *proto.RpcConfig, id int32) (fs2server.EquipInst, *fs2server.NewEquipConfig, bool) {
	if id <= 0 {
		return fs2server.EquipInst{}, nil, false
	}
	inst, ok := st.EquipInstanceByID(uint32(id))
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return fs2server.EquipInst{}, nil, false
	}
	ecfg, ok := fs2server.NewEquipConfigByKey(inst.Type)
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return fs2server.EquipInst{}, nil, false
	}
	return inst, ecfg, true
}

func growthCash(rules *fs2server.EquipGrowthRules, pick func(*fs2server.EquipGrowthRules) int64) int64 {
	if rules == nil {
		return 0
	}
	return pick(rules)
}

// ---- 强化 ----

func sendStrengthenNeed(a *fs2server.PlayerActor, cfg *proto.RpcConfig, id int32, cash int64, need map[string]int64) {
	sendEquip2(a, cfg, fnClientEquip2StrengthenNeed, []interface{}{id, cash, equip2NeedMaps(need)})
}

func sendStrengthenResult(a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	inst fs2server.EquipInst, ecfg *fs2server.NewEquipConfig) {
	sendEquip2(a, cfg, fnClientEquip2Strengthen, []interface{}{
		map[string]interface{}{
			"id":         int32(inst.ID),
			"count":      inst.Strengthen,
			"attrs":      equip2AttrMaps(fs2server.EquipStrengthenAttrs(ecfg, inst.Strengthen)),
			"next_attrs": equip2AttrMaps(fs2server.EquipStrengthenAttrs(ecfg, inst.Strengthen+1)),
		},
	})
}

func handleEquipStrengthenNeed(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipStrengthenMax(ecfg.LevelLimit)
	if maxCount <= 0 {
		equipGrowthTip(a, cfg, "strengthenNoConfig")
		return false
	}
	if inst.Strengthen >= maxCount {
		equipGrowthTip(a, cfg, "strengthenMax")
		return false
	}
	need, ok := fs2server.EquipStrengthenCost(ecfg, st.School, inst.Strengthen+1)
	if !ok {
		equipGrowthTip(a, cfg, "strengthenNoConfig")
		return false
	}
	cash := growthCash(fs2server.EquipGrowthRulesTable(), func(g *fs2server.EquipGrowthRules) int64 {
		return g.Strengthen.CashPerLevel
	})
	sendStrengthenNeed(a, cfg, id, cash, need)
	return false
}

func handleEquipDoStrengthen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipStrengthenMax(ecfg.LevelLimit)
	if maxCount <= 0 {
		equipGrowthTip(a, cfg, "strengthenNoConfig")
		return false
	}
	if inst.Strengthen >= maxCount {
		equipGrowthTip(a, cfg, "strengthenMax")
		return false
	}
	next := inst.Strengthen + 1
	need, ok := fs2server.EquipStrengthenCost(ecfg, st.School, next)
	if !ok {
		equipGrowthTip(a, cfg, "strengthenNoConfig")
		return false
	}
	for cType, count := range need {
		if count > 0 && int64(st.Items[cType]) < count {
			equipGrowthTip(a, cfg, "materialNotEnough")
			sendStrengthenNeed(a, cfg, id,
				growthCash(fs2server.EquipGrowthRulesTable(), func(g *fs2server.EquipGrowthRules) int64 {
					return g.Strengthen.CashPerLevel
				}), need)
			return false
		}
	}
	for cType, count := range need {
		if count > 0 && !consumeItemCount(a, cfg, cType, uint32(count)) {
			equipGrowthTip(a, cfg, "materialNotEnough")
			return false
		}
	}
	inst.Strengthen = next
	st.EquipInstances[inst.ID] = inst
	// 活动面板「装备强化」每成功强化一次计 1 次（handler 返回 true 后统一落盘）。
	fs2server.AddActivityDaily(st, fs2server.ActivityEquipStrengthen, 1)
	sendStrengthenResult(a, cfg, inst, ecfg)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 强化 %d(%s) -> %d/%d", st.UID, inst.ID, inst.Type, inst.Strengthen, maxCount)
	return true
}

// ---- 镶金 ----

func sendOrangeNeed(a *fs2server.PlayerActor, cfg *proto.RpcConfig, id int32, cash int64, need map[string]int64) {
	sendEquip2(a, cfg, fnClientEquip2OrangeNeed, []interface{}{id, cash, equip2NeedMaps(need)})
}

func sendOrangeResult(a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	inst fs2server.EquipInst, ecfg *fs2server.NewEquipConfig) {
	sendEquip2(a, cfg, fnClientEquip2Orange, []interface{}{
		map[string]interface{}{
			"id":         int32(inst.ID),
			"count":      inst.Orange,
			"attrs":      equip2AttrMaps(fs2server.EquipOrangeAttrs(ecfg, inst.Orange)),
			"next_attrs": equip2AttrMaps(fs2server.EquipOrangeAttrs(ecfg, inst.Orange+1)),
		},
	})
}

func handleEquipOrangeNeed(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipOrangeMax()
	if maxCount <= 0 {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return false
	}
	if inst.Orange >= maxCount {
		equipGrowthTip(a, cfg, "orangeMax")
		return false
	}
	if _, _, ok := fs2server.EquipOrangeBase(ecfg); !ok {
		equipGrowthTip(a, cfg, "orangeNoAttr")
		return false
	}
	needCount, ok := fs2server.EquipOrangeFragmentNeed(inst.Type, inst.Orange+1)
	if !ok {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return false
	}
	rules := fs2server.EquipGrowthRulesTable()
	need := map[string]int64{rules.Orange.FragmentType: int64(needCount)}
	cash := growthCash(rules, func(g *fs2server.EquipGrowthRules) int64 { return g.Orange.CashPerLevel })
	sendOrangeNeed(a, cfg, id, cash, need)
	return false
}

func handleEquipDoOrange(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipOrangeMax()
	if maxCount <= 0 {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return false
	}
	if inst.Orange >= maxCount {
		equipGrowthTip(a, cfg, "orangeMax")
		return false
	}
	if _, _, ok := fs2server.EquipOrangeBase(ecfg); !ok {
		equipGrowthTip(a, cfg, "orangeNoAttr")
		return false
	}
	needCount, ok := fs2server.EquipOrangeFragmentNeed(inst.Type, inst.Orange+1)
	if !ok {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return false
	}
	rules := fs2server.EquipGrowthRulesTable()
	fragment := rules.Orange.FragmentType
	if int64(st.Items[fragment]) < int64(needCount) {
		equipGrowthTip(a, cfg, "orangeNoFragment")
		sendOrangeNeed(a, cfg, id,
			growthCash(rules, func(g *fs2server.EquipGrowthRules) int64 { return g.Orange.CashPerLevel }),
			map[string]int64{fragment: int64(needCount)})
		return false
	}
	if !consumeItemCount(a, cfg, fragment, uint32(needCount)) {
		equipGrowthTip(a, cfg, "orangeNoFragment")
		return false
	}
	inst.Orange++
	st.EquipInstances[inst.ID] = inst
	sendOrangeResult(a, cfg, inst, ecfg)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 镶金 %d(%s) -> %d/%d", st.UID, inst.ID, inst.Type, inst.Orange, maxCount)
	return true
}

// ---- 升阶 ----

func sendUpgradeNeed(a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	id int32, cash int64, plan *fs2server.EquipUpgradePlan) {
	need := make([]interface{}, 0, len(plan.Blueprints))
	for _, typ := range plan.Blueprints {
		need = append(need, map[string]interface{}{"type": typ, "cnt": int32(1)})
	}
	sendEquip2(a, cfg, fnClientEquip2UpgradeNeed, []interface{}{id, cash, need, plan.TargetType})
}

func handleEquipUpgradeNeed(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	_, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	plan, reason := fs2server.EquipUpgradePlanFor(ecfg)
	if reason != "" {
		equipGrowthTip(a, cfg, reason)
		return false
	}
	cash := growthCash(fs2server.EquipGrowthRulesTable(), func(g *fs2server.EquipGrowthRules) int64 {
		return g.Upgrade.Cash
	})
	sendUpgradeNeed(a, cfg, id, cash, plan)
	return false
}

func handleEquipDoUpgrade(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	plan, reason := fs2server.EquipUpgradePlanFor(ecfg)
	if reason != "" {
		equipGrowthTip(a, cfg, reason)
		return false
	}
	blueprint := ""
	for _, typ := range plan.Blueprints {
		if st.Items[typ] > 0 {
			blueprint = typ
			break
		}
	}
	if blueprint == "" {
		equipGrowthTip(a, cfg, "upgradeNoBlueprint")
		return false
	}
	if !consumeItemCount(a, cfg, blueprint, 1) {
		equipGrowthTip(a, cfg, "upgradeNoBlueprint")
		return false
	}
	inst.Type = plan.TargetType
	st.EquipInstances[inst.ID] = inst
	sendEquip2(a, cfg, fnClientEquip2Upgrade, []interface{}{equip2InfoMap(inst)})
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 升阶 %d %s -> %s", st.UID, inst.ID, ecfg.Key, inst.Type)
	return true
}

// ---- 宝石 ----

func equipGemInfoList(st *fs2server.PlayerState, inst fs2server.EquipInst) []interface{} {
	ecfg, ok := fs2server.NewEquipConfigByKey(inst.Type)
	if !ok {
		return nil
	}
	holes := fs2server.EquipGemHoles(ecfg)
	out := make([]interface{}, 0, holes)
	for i, gemType := range inst.Holes {
		if int32(i) >= holes {
			break
		}
		if gemType == "" {
			continue
		}
		prop, val, ok := fs2server.EquipGemAttr(gemType)
		if !ok {
			continue
		}
		out = append(out, map[string]interface{}{
			"gem":       gemType,
			"hole":      int32(i + 1),
			"attr_tips": fmt.Sprintf("%s +%d", fs2server.EquipGemAttrLabel(prop), val),
		})
	}
	return out
}

func sendGemInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, inst fs2server.EquipInst) {
	sendEquip2(a, cfg, fnClientGem2Info, []interface{}{int32(inst.ID), equipGemInfoList(a.State, inst)})
}

func handleEquipGemInfo(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	inst, _, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	sendGemInfo(a, cfg, inst)
	return false
}

// gemTypeByItemID 按物品实例 id 反查 cType。
func gemTypeByItemID(st *fs2server.PlayerState, itemID uint32) (string, bool) {
	for cType, instID := range st.ItemInst {
		if instID == itemID {
			return cType, true
		}
	}
	return "", false
}

func handleEquipGemEmbody(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	itemID, ok := equip2ArgInt32(args, 1)
	if !ok {
		return false
	}
	place, ok := equip2ArgInt32(args, 2)
	if !ok {
		return false
	}
	return gemEmbody(st, a, cfg, uint32(id), itemID, place)
}

// gemEmbody 新版/旧版镶嵌共用核心：校验孔位、消耗宝石、写孔位并回包。
func gemEmbody(st *fs2server.PlayerState, a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	id uint32, itemID int32, place int32) bool {
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, int32(id))
	if !ok {
		return false
	}
	holes := fs2server.EquipGemHoles(ecfg)
	if place <= 0 || place > holes {
		equipGrowthTip(a, cfg, "gemHoleInvalid")
		return false
	}
	for int32(len(inst.Holes)) < holes {
		inst.Holes = append(inst.Holes, "")
	}
	if inst.Holes[place-1] != "" {
		equipGrowthTip(a, cfg, "gemHoleOccupied")
		return false
	}
	// 优先按宝石独立实例查；旧档未拆分的堆叠宝石回退 ItemInst（兼容路径）。
	gemType, isGemInst := GemItemByID(st, uint32(itemID))
	if !isGemInst {
		var found bool
		gemType, found = gemTypeByItemID(st, uint32(itemID))
		if !found || st.Items[gemType] == 0 {
			equipGrowthTip(a, cfg, "gemNoItem")
			return false
		}
	}
	item, ok := fs2server.EquipGemItem(gemType)
	if !ok || item.Gem == 0 {
		equipGrowthTip(a, cfg, "gemInvalid")
		return false
	}
	if _, _, ok := fs2server.EquipGemAttr(gemType); !ok {
		equipGrowthTip(a, cfg, "gemInvalid")
		return false
	}
	if isGemInst {
		if _, ok := ConsumeGemItem(a, cfg, uint32(itemID)); !ok {
			equipGrowthTip(a, cfg, "gemNoItem")
			return false
		}
	} else if !consumeItemCount(a, cfg, gemType, 1) {
		equipGrowthTip(a, cfg, "gemNoItem")
		return false
	}
	inst.Holes[place-1] = gemType
	st.EquipInstances[inst.ID] = inst
	sendEquip2(a, cfg, fnClientGem2HoleStat, []interface{}{int32(inst.ID), place, int32(1)})
	sendGemInfo(a, cfg, inst)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 镶嵌 %d(%s) 孔%d %s", st.UID, inst.ID, inst.Type, place, gemType)
	return true
}

func handleEquipGemTakedown(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	id, ok := equip2ArgInt32(args, 0)
	if !ok {
		return false
	}
	place, ok := equip2ArgInt32(args, 1)
	if !ok {
		return false
	}
	return gemTakedown(st, a, cfg, uint32(id), place)
}

// gemTakedown 新版/旧版摘除共用核心：清孔位、退回宝石并回包。
func gemTakedown(st *fs2server.PlayerState, a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	id uint32, place int32) bool {
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, int32(id))
	if !ok {
		return false
	}
	holes := fs2server.EquipGemHoles(ecfg)
	if place <= 0 || place > holes || int32(len(inst.Holes)) < place {
		equipGrowthTip(a, cfg, "gemHoleInvalid")
		return false
	}
	gemType := inst.Holes[place-1]
	if gemType == "" {
		equipGrowthTip(a, cfg, "gemHoleEmpty")
		return false
	}
	inst.Holes[place-1] = ""
	st.EquipInstances[inst.ID] = inst
	if err := GrantShajieItem(a, cfg, gemType, 1); err != nil {
		log.Printf("equip2: uid=%d 退回宝石 %s 失败: %v", st.UID, gemType, err)
	}
	sendEquip2(a, cfg, fnClientGem2HoleStat, []interface{}{int32(inst.ID), place, int32(0)})
	sendGemInfo(a, cfg, inst)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 摘除 %d(%s) 孔%d %s", st.UID, inst.ID, inst.Type, place, gemType)
	return true
}

// handleLegacyGemEmbody 1138：旧面板只带 equip key，解析实例后复用镶嵌核心。
func handleLegacyGemEmbody(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	key, ok := equip2ArgString(args, 0)
	if !ok || key == "" {
		return false
	}
	itemID, ok := equip2ArgInt32(args, 1)
	if !ok {
		return false
	}
	place, ok := equip2ArgInt32(args, 2)
	if !ok {
		return false
	}
	id, ok := resolveGemEquipInstanceID(st, key)
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return false
	}
	return gemEmbody(st, a, cfg, id, itemID, place)
}

// handleLegacyGemTakedown 1149：旧面板按 equip key 摘除宝石。
func handleLegacyGemTakedown(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	key, ok := equip2ArgString(args, 0)
	if !ok || key == "" {
		return false
	}
	place, ok := equip2ArgInt32(args, 1)
	if !ok {
		return false
	}
	id, ok := resolveGemEquipInstanceID(st, key)
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return false
	}
	return gemTakedown(st, a, cfg, id, place)
}

// ---- 注册 ----

// RegisterEquipGrowthHandlers 注册 P3-P6 的 C2S 协议。
func RegisterEquipGrowthHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("equip_growth: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}

	reg(fnServerEquip2Strengthen, handleEquipStrengthenNeed)
	reg(fnServerEquip2DoStrengthen, handleEquipDoStrengthen)
	reg(fnServerEquip2Orange, handleEquipOrangeNeed)
	reg(fnServerEquip2DoOrange, handleEquipDoOrange)
	reg(fnServerEquip2Upgrade, handleEquipUpgradeNeed)
	reg(fnServerEquip2DoUpgrade, handleEquipDoUpgrade)
	reg(fnServerGem2Info, handleEquipGemInfo)
	reg(fnServerGem2Embody, handleEquipGemEmbody)
	reg(fnServerGem2Takedown, handleEquipGemTakedown)
	// 1138/1149 旧宝石协议：equip key → 实例 id 后复用同一核心。
	reg(fnServerGemEmbody, handleLegacyGemEmbody)
	reg(fnServerGemTakedown, handleLegacyGemTakedown)
}
