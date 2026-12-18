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
	equipcfg "fs2server/internal/equip"
	"log"

	"fs2server"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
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
//
// 旧装备（GE/BE/PE/OE/BT/PT）不走新版强化/升阶/熔炼体系：
//   - 强化走旧协议 630（handleLegacyEquipStrengthen，按 equip key）；
//   - 宝石走 gemTargetByID（新版/旧版统一，见该函数）。
//
// 因此旧实例在这里只静默返回 false，不再下发 equipNotOwned：
// 客户端选装备时会并发探测 1634/1639，若回「没有这件装备」就会在界面上
// 弹红字，而装备其实是存在的（只是属于旧体系）。
func equipGrowthInstance(st *fs2server.PlayerState, a *fs2server.PlayerActor,
	cfg *proto.RpcConfig, id int32) (fs2server.EquipInst, *equipcfg.NewEquipConfig, bool) {
	if id <= 0 {
		return fs2server.EquipInst{}, nil, false
	}
	inst, ok := st.EquipInstanceByID(uint32(id))
	if !ok {
		if _, isLegacy := st.LegacyEquipInstanceByID(uint32(id)); isLegacy {
			return fs2server.EquipInst{}, nil, false
		}
		equipGrowthTip(a, cfg, "equipNotOwned")
		return fs2server.EquipInst{}, nil, false
	}
	ecfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return fs2server.EquipInst{}, nil, false
	}
	return inst, ecfg, true
}

func growthCash(rules *equipcfg.EquipGrowthRules, pick func(*equipcfg.EquipGrowthRules) int64) int64 {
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
	inst fs2server.EquipInst, ecfg *equipcfg.NewEquipConfig) {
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
	if !guardArgCount(a, fnServerEquip2Strengthen, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2Strengthen, args, 0, 1, validate.MaxInt32)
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
	cash := growthCash(fs2server.EquipGrowthRulesTable(), func(g *equipcfg.EquipGrowthRules) int64 {
		return g.Strengthen.CashPerLevel
	})
	sendStrengthenNeed(a, cfg, id, cash, need)
	return false
}

func handleEquipDoStrengthen(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquip2DoStrengthen, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2DoStrengthen, args, 0, 1, validate.MaxInt32)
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
				growthCash(fs2server.EquipGrowthRulesTable(), func(g *equipcfg.EquipGrowthRules) int64 {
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
	fs2server.ActivityProgress(st, fs2server.ActivityEquipStrengthen, 1)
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
	inst fs2server.EquipInst, ecfg *equipcfg.NewEquipConfig) {
	sendEquip2(a, cfg, fnClientEquip2Orange, []interface{}{
		map[string]interface{}{
			"id":         int32(inst.ID),
			"count":      inst.Orange,
			"attrs":      equip2AttrMaps(fs2server.EquipOrangeAttrs(ecfg, inst.Orange)),
			"next_attrs": equip2AttrMaps(fs2server.EquipOrangeAttrs(ecfg, inst.Orange+fs2server.EquipOrangeStep(inst.Type))),
		},
	})
}

// ---- 旧装备镶金（原作没有，按新版规则补） ----
//
// 旧装备只存在于 st.LegacyEquipInstances，走不到 equipGrowthInstance（那是新版表）。
// 这里在两条 631/630 系协议入口先探一次：命中旧实例就按旧表处理，
// 没命中返回 done=false 交回新版逻辑。

func legacyOrangePairs(ecfg *fs2server.LegacyEquipConfig, count int32) []fs2server.EquipAttrPair {
	label, val, ok := fs2server.LegacyOrangeAttr(ecfg, count)
	if !ok {
		return nil
	}
	g := fs2server.EquipGrowthRulesTable()
	if g == nil {
		return nil
	}
	prop, ok := g.PropExKeys[label]
	if !ok || prop == "" {
		return nil
	}
	pid, ok := config.PropNameToID(prop)
	if !ok {
		return nil
	}
	return []fs2server.EquipAttrPair{{Key: pid, Val: val}}
}

func legacyOrangeNeed(st *fs2server.PlayerState, a *fs2server.PlayerActor, id int32, cfg *proto.RpcConfig) (bool, bool) {
	inst, ok := st.LegacyEquipInstanceByID(uint32(id))
	if !ok {
		return false, false
	}
	ecfg, ok := fs2server.LegacyEquipConfigByKey(inst.Type)
	if !ok {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return true, false
	}
	capCnt := fs2server.LegacyOrangeCap(ecfg)
	if capCnt <= 0 {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return true, false
	}
	if inst.Orange >= capCnt {
		equipGrowthTip(a, cfg, "orangeMax")
		return true, false
	}
	if _, _, ok := fs2server.LegacyOrangeAttr(ecfg, inst.Orange+fs2server.LegacyOrangeStep(capCnt)); !ok {
		if _, _, ok0 := fs2server.LegacyOrangeAttr(ecfg, inst.Orange+1); !ok0 {
			equipGrowthTip(a, cfg, "orangeNoAttr")
			return true, false
		}
	}
	rules := fs2server.EquipGrowthRulesTable()
	step := fs2server.LegacyOrangeStep(capCnt)
	need := map[string]int64{rules.Orange.FragmentType: int64(step)}
	cash := growthCash(rules, func(g *equipcfg.EquipGrowthRules) int64 { return g.Orange.CashPerLevel })
	sendOrangeNeed(a, cfg, id, cash, need)
	// 1635 只带 id/cash/need，客户端镶金面板的「已镶 N/M」「当前/下次效果」是从 gold 里读的，
	// 所以这里再补一条 1634 形状的回包，把 count/attrs/next_attrs 一次性灌进 _equip_gold_info。
	sendEquip2(a, cfg, fnClientEquip2Orange, []interface{}{
		map[string]interface{}{
			"id":         int32(inst.ID),
			"count":      inst.Orange,
			"attrs":      equip2AttrMaps(legacyOrangePairs(ecfg, inst.Orange)),
			"next_attrs": equip2AttrMaps(legacyOrangePairs(ecfg, inst.Orange+step)),
		},
	})
	return true, false
}

func legacyOrangeDo(st *fs2server.PlayerState, a *fs2server.PlayerActor, id int32, cfg *proto.RpcConfig) (bool, bool) {
	inst, ok := st.LegacyEquipInstanceByID(uint32(id))
	if !ok {
		return false, false
	}
	ecfg, ok := fs2server.LegacyEquipConfigByKey(inst.Type)
	if !ok {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return true, false
	}
	capCnt := fs2server.LegacyOrangeCap(ecfg)
	if capCnt <= 0 {
		equipGrowthTip(a, cfg, "orangeNoConfig")
		return true, false
	}
	if inst.Orange >= capCnt {
		equipGrowthTip(a, cfg, "orangeMax")
		return true, false
	}
	if _, _, ok := fs2server.LegacyOrangeAttr(ecfg, inst.Orange+1); !ok {
		equipGrowthTip(a, cfg, "orangeNoAttr")
		return true, false
	}
	step := fs2server.LegacyOrangeStep(capCnt)
	rules := fs2server.EquipGrowthRulesTable()
	fragment := rules.Orange.FragmentType
	if int64(st.Items[fragment]) < int64(step) {
		equipGrowthTip(a, cfg, "orangeNoFragment")
		sendOrangeNeed(a, cfg, id,
			growthCash(rules, func(g *equipcfg.EquipGrowthRules) int64 { return g.Orange.CashPerLevel }),
			map[string]int64{fragment: int64(step)})
		return true, false
	}
	if !consumeItemCount(a, cfg, fragment, uint32(step)) {
		equipGrowthTip(a, cfg, "orangeNoFragment")
		return true, false
	}
	inst.Orange += step
	if inst.Orange > capCnt {
		inst.Orange = capCnt
	}
	st.LegacyEquipInstances[inst.ID] = inst
	sendEquip2(a, cfg, fnClientEquip2Orange, []interface{}{
		map[string]interface{}{
			"id":         int32(inst.ID),
			"count":      inst.Orange,
			"attrs":      equip2AttrMaps(legacyOrangePairs(ecfg, inst.Orange)),
			"next_attrs": equip2AttrMaps(legacyOrangePairs(ecfg, inst.Orange+step)),
		},
	})
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧装备镶金 %d(%s) -> %d/%d", st.UID, inst.ID, inst.Type, inst.Orange, capCnt)
	return true, true
}

func handleEquipOrangeNeed(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquip2Orange, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2Orange, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	if done, ret := legacyOrangeNeed(st, a, id, cfg); done {
		return ret
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipOrangeCap(inst.Type)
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
	cash := growthCash(rules, func(g *equipcfg.EquipGrowthRules) int64 { return g.Orange.CashPerLevel })
	sendOrangeNeed(a, cfg, id, cash, need)
	return false
}

func handleEquipDoOrange(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquip2DoOrange, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2DoOrange, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	if done, ret := legacyOrangeDo(st, a, id, cfg); done {
		return ret
	}
	inst, ecfg, ok := equipGrowthInstance(st, a, cfg, id)
	if !ok {
		return false
	}
	maxCount := fs2server.EquipOrangeCap(inst.Type)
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
			growthCash(rules, func(g *equipcfg.EquipGrowthRules) int64 { return g.Orange.CashPerLevel }),
			map[string]int64{fragment: int64(needCount)})
		return false
	}
	if !consumeItemCount(a, cfg, fragment, uint32(needCount)) {
		equipGrowthTip(a, cfg, "orangeNoFragment")
		return false
	}
	inst.Orange += needCount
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
	if !guardArgCount(a, fnServerEquip2Upgrade, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2Upgrade, args, 0, 1, validate.MaxInt32)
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
	cash := growthCash(fs2server.EquipGrowthRulesTable(), func(g *equipcfg.EquipGrowthRules) int64 {
		return g.Upgrade.Cash
	})
	sendUpgradeNeed(a, cfg, id, cash, plan)
	return false
}

func handleEquipDoUpgrade(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquip2DoUpgrade, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerEquip2DoUpgrade, args, 0, 1, validate.MaxInt32)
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

// ---- 宝石目标（新版 / 旧版统一视图） ----

// gemTarget 把「新版 EquipInst」和「旧版 LegacyEquipInst」抽象成同一个视图，
// 让宝石镶嵌/摘除/查询三条链路不再区分装备版本。
//
// 两套实例的孔位、属性存储口径完全一致：
//   - 孔数都来自 EquipGemSlotCount(key)（key 首字母品质档 + 套装额外孔）；
//   - 每孔属性都存 st.EquipGemAttrs[实例id][孔号]。
//
// 差异只在写回哪张实例表，由 commit 闭包封装。
type gemTarget struct {
	id         uint32
	key        string
	holes      []string // 长度已对齐到 slotCount
	slotCount  int32
	levelLimit int32
	placeIndex int32
	commit     func(holes []string)
}

// gemTargetByID 按实例 id 解析宝石目标：先新版，再旧版。
func gemTargetByID(st *fs2server.PlayerState, id int32) (gemTarget, bool) {
	if st == nil || id <= 0 {
		return gemTarget{}, false
	}
	if inst, ok := st.EquipInstanceByID(uint32(id)); ok {
		ecfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
		if !ok {
			return gemTarget{}, false
		}
		slot := fs2server.EquipGemSlotCount(inst.Type)
		holes := inst.Holes
		if int(slot) > len(holes) {
			next := make([]string, slot)
			copy(next, holes)
			holes = next
		}
		return gemTarget{
			id: inst.ID, key: inst.Type, holes: holes, slotCount: slot,
			levelLimit: ecfg.LevelLimit, placeIndex: ecfg.PlaceIndex,
			commit: func(h []string) {
				inst.Holes = h
				st.EquipInstances[inst.ID] = inst
			},
		}, true
	}
	if inst, ok := st.LegacyEquipInstanceByID(uint32(id)); ok {
		cfg, ok := fs2server.LegacyEquipConfigByKey(inst.Type)
		if !ok {
			return gemTarget{}, false
		}
		slot := fs2server.LegacyEquipHoleCount(inst.Type)
		holes := inst.Holes
		if int(slot) > len(holes) {
			next := make([]string, slot)
			copy(next, holes)
			holes = next
		}
		return gemTarget{
			id: inst.ID, key: inst.Type, holes: holes, slotCount: slot,
			levelLimit: cfg.LevelLimit, placeIndex: cfg.PlaceIndex,
			commit: func(h []string) {
				inst.Holes = h
				st.LegacyEquipInstances[inst.ID] = inst
			},
		}, true
	}
	return gemTarget{}, false
}

func equipGemInfoList(st *fs2server.PlayerState, id uint32, key string, holes []string) []interface{} {
	slot := fs2server.EquipGemSlotCount(key)
	if slot <= 0 {
		return nil
	}
	out := make([]interface{}, 0, slot)
	for i, gemType := range holes {
		if int32(i) >= slot {
			break
		}
		if gemType == "" {
			continue
		}
		tips := ""
		if attr, ok := st.EquipGemAttrs[id][int32(i+1)]; ok {
			tips = fs2server.GemAttrTips(gemType, attr)
		}
		if tips == "" {
			if attr, ok := fs2server.GemAttrFallback(gemType, id, int32(i+1)); ok {
				tips = fs2server.GemAttrTips(gemType, attr)
			}
		}
		if tips == "" {
			if prop, val, ok := fs2server.EquipGemAttr(gemType); ok {
				tips = fmt.Sprintf("%s +%d", fs2server.EquipGemAttrLabel(prop), val)
			}
		}
		out = append(out, map[string]interface{}{
			"gem":       gemType,
			"hole":      int32(i + 1),
			"attr_tips": tips,
		})
	}
	return out
}

func sendGemInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, t gemTarget) {
	sendEquip2(a, cfg, fnClientGem2Info, []interface{}{int32(t.id), equipGemInfoList(a.State, t.id, t.key, t.holes)})
}

func handleEquipGemInfo(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGem2Info, args, 1, 1) {
		return false
	}
	id, ok := guardInt32(a, fnServerGem2Info, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	t, ok := gemTargetByID(st, id)
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return false
	}
	sendGemInfo(a, cfg, t)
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
	if !guardArgCount(a, fnServerGem2Embody, args, 3, 3) {
		return false
	}
	id, ok := guardInt32(a, fnServerGem2Embody, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGem2Embody, args, 1, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	place, ok := guardInt32(a, fnServerGem2Embody, args, 2, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	return gemEmbody(st, a, cfg, uint32(id), itemID, place)
}

// gemEmbody 新版/旧版镶嵌共用核心：校验孔位、消耗宝石、写孔位并回包。
func gemEmbody(st *fs2server.PlayerState, a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	id uint32, itemID int32, place int32) bool {
	t, ok := gemTargetByID(st, int32(id))
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return false
	}
	holes := t.slotCount
	if place <= 0 || place > holes {
		equipGrowthTip(a, cfg, "gemHoleInvalid")
		return false
	}
	if t.holes[place-1] != "" {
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
	// 客户端权威规则：镶嵌等级门槛、孔位颜色、镶嵌铜钱（等级²×系数）。
	if need := fs2server.GemEmbedLevel(gemType); t.levelLimit < need {
		equipGrowthTip(a, cfg, "gemEquipLevel")
		return false
	}
	if !fs2server.GemColorAllowed(gemType, t.placeIndex, place) {
		equipGrowthTip(a, cfg, "gemHoleColor")
		return false
	}
	cash := fs2server.GemEmbedCash(gemType)
	if st.Cash < uint64(cash) {
		equipGrowthTip(a, cfg, "cashNotEnough")
		return false
	}
	attr, hasAttr := fs2server.GemAttr{}, false
	if isGemInst {
		if v, ok := st.GemAttrs[uint32(itemID)]; ok && v.AttrID != "" {
			attr, hasAttr = v, true
		}
	}
	if !hasAttr {
		if rolled, ok := fs2server.GemAttrFallback(gemType, t.id, place); ok {
			attr, hasAttr = rolled, true
		}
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
	if cash > 0 {
		fs2server.DeductCash(st, uint64(cash))
	}
	if hasAttr {
		fs2server.EnsureEquipGemAttrs(st)
		if st.EquipGemAttrs[t.id] == nil {
			st.EquipGemAttrs[t.id] = map[int32]fs2server.GemAttr{}
		}
		st.EquipGemAttrs[t.id][place] = attr
	}
	t.holes[place-1] = gemType
	t.commit(t.holes)
	sendEquip2(a, cfg, fnClientGem2HoleStat, []interface{}{int32(t.id), place, int32(1)})
	sendGemInfo(a, cfg, t)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 镶嵌 %d(%s) 孔%d %s", st.UID, t.id, t.key, place, gemType)
	return true
}

func handleEquipGemTakedown(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGem2Takedown, args, 2, 2) {
		return false
	}
	id, ok := guardInt32(a, fnServerGem2Takedown, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	place, ok := guardInt32(a, fnServerGem2Takedown, args, 1, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	return gemTakedown(st, a, cfg, uint32(id), place)
}
