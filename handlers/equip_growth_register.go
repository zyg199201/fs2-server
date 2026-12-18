package handlers

// equip_growth_register.go —— 宝石拆除与处理器注册（由 equip_growth.go 拆分，仅文件组织调整，语义不变）。

import (
	"log"

	"fs2server"
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// gemTakedown 新版/旧版摘除共用核心：清孔位、退回宝石并回包。
func gemTakedown(st *fs2server.PlayerState, a *fs2server.PlayerActor, cfg *proto.RpcConfig,
	id uint32, place int32) bool {
	t, ok := gemTargetByID(st, int32(id))
	if !ok {
		equipGrowthTip(a, cfg, "equipNotOwned")
		return false
	}
	if place <= 0 || place > t.slotCount || int32(len(t.holes)) < place {
		equipGrowthTip(a, cfg, "gemHoleInvalid")
		return false
	}
	gemType := t.holes[place-1]
	if gemType == "" {
		equipGrowthTip(a, cfg, "gemHoleEmpty")
		return false
	}
	attr, hasAttr := fs2server.GemAttr{}, false
	if v, ok := st.EquipGemAttrs[t.id][place]; ok && v.AttrID != "" {
		attr, hasAttr = v, true
	}
	if !hasAttr {
		if rolled, ok := fs2server.GemAttrFallback(gemType, t.id, place); ok {
			attr, hasAttr = rolled, true
		}
	}
	cash := int64(0)
	if rules := fs2server.EquipGrowthRulesTable(); rules != nil {
		cash = rules.Gem.TakedownCash
	}
	if st.Cash < uint64(cash) {
		equipGrowthTip(a, cfg, "cashNotEnough")
		return false
	}
	// 镶嵌后再摘除的宝石按客户端提示转为绑定（cType 末位 0），属性保留。
	outType := fs2server.GemBindType(gemType)
	if _, ok := fs2server.EquipGemItem(outType); !ok {
		outType = gemType
	}
	if hasAttr {
		if err := GrantGemItemWithAttr(a, cfg, outType, attr); err != nil {
			equipGrowthTip(a, cfg, "gemBagFull")
			log.Printf("equip2: uid=%d 退回宝石 %s 失败: %v", st.UID, outType, err)
			return false
		}
	} else if err := GrantGemItem(a, cfg, outType, 1); err != nil {
		equipGrowthTip(a, cfg, "gemBagFull")
		log.Printf("equip2: uid=%d 退回宝石 %s 失败: %v", st.UID, outType, err)
		return false
	}
	if cash > 0 {
		fs2server.DeductCash(st, uint64(cash))
	}
	if byHole := st.EquipGemAttrs[t.id]; byHole != nil {
		delete(byHole, place)
		if len(byHole) == 0 {
			delete(st.EquipGemAttrs, t.id)
		}
	}
	t.holes[place-1] = ""
	t.commit(t.holes)
	sendEquip2(a, cfg, fnClientGem2HoleStat, []interface{}{int32(t.id), place, int32(0)})
	sendGemInfo(a, cfg, t)
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 摘除 %d(%s) 孔%d %s -> %s", st.UID, t.id, t.key, place, gemType, outType)
	return true
}

// handleLegacyGemEmbody 1138：旧面板只带 equip key，解析实例后复用镶嵌核心。
func handleLegacyGemEmbody(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemEmbody, args, 3, 3) {
		return false
	}
	key, ok := guardString(a, fnServerGemEmbody, args, 0, 64, false)
	if !ok {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGemEmbody, args, 1, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	place, ok := guardInt32(a, fnServerGemEmbody, args, 2, 1, validate.MaxInt32)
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
	if !guardArgCount(a, fnServerGemTakedown, args, 2, 2) {
		return false
	}
	key, ok := guardString(a, fnServerGemTakedown, args, 0, 64, false)
	if !ok {
		return false
	}
	place, ok := guardInt32(a, fnServerGemTakedown, args, 1, 1, validate.MaxInt32)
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
