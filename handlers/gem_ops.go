package handlers

// gem_ops.go —— 宝石结晶、批量结晶、切换属性/高级结晶、焕彩。
//
// 客户端只负责展示服务端文本（1129/1130/1123/1127 的旧/新属性串），
// 属性种类、极品度与费用全部来自 equip_rules.json 的 growth.gem 配置。
// 待确认结果存 PlayerState.GemSessions（内存），确认协议再落到 GemAttrs。

import (
	proto "fs2server/internal/protocol"
	"log"

	"fs2server"
	"fs2server/internal/validate"
)

const (
	fnServerGemRime            = "rpc_server_gem_rime"                     // 1143
	fnServerGemRimeConfirm     = "rpc_server_gem_rime_confirm"             // 1146
	fnServerGemRimeMulti       = "rpc_server_gem_rime_multi"               // 1147
	fnServerGemRimeMultiSelect = "rpc_server_gem_rime_multi_select"        // 1148
	fnServerGemChangeAttr      = "rpc_server_gem_change_attribute"         // 1135
	fnServerGemChangeAttrConf  = "rpc_server_gem_change_attribute_confirm" // 1136
	fnServerGemRimeAdv         = "rpc_server_gem_rime_adv"                 // 1144
	fnServerGemRimeAdvConfirm  = "rpc_server_gem_rime_adv_confirm"         // 1145
	fnServerGemReplaceColor    = "rpc_server_gem_replace_color"            // 1142

	fnClientGemRimeAttr     = "rpc_client_gem_rime_attr"        // 1129
	fnClientGemRimeSuss     = "rpc_client_gem_rime_suss"        // 1131
	fnClientGemRimeMulti    = "rpc_client_gem_rime_multi_attr"  // 1130
	fnClientGemChangeAttr   = "rpc_client_gem_change_attribute" // 1123
	fnClientGemRimeAdvAttr  = "rpc_client_gem_rime_adv_attr"    // 1127
	fnClientGemRimeAdvSuss  = "rpc_client_gem_rime_adv_suss"    // 1128
	fnClientGemReplaceColor = "rpc_client_gem_replace_color"    // 1126
)

// gemOpInstance 取背包中的宝石实例与属性；属性缺失时按稳定种子补齐。
func gemOpInstance(st *fs2server.PlayerState, itemID uint32) (string, fs2server.GemAttr, bool) {
	cType, ok := GemItemByID(st, itemID)
	if !ok {
		return "", fs2server.GemAttr{}, false
	}
	attr, ok := st.GemAttrs[itemID]
	if !ok || attr.AttrID == "" {
		rolled, ok := fs2server.GemAttrFallbackBag(cType, itemID)
		if !ok {
			return "", fs2server.GemAttr{}, false
		}
		attr = rolled
		st.GemAttrs[itemID] = rolled
	} else if _, _, _, usable := fs2server.GemAttrValue(cType, attr); !usable {
		rolled, ok := fs2server.GemAttrFallbackBag(cType, itemID)
		if !ok {
			return "", fs2server.GemAttr{}, false
		}
		attr = rolled
		st.GemAttrs[itemID] = rolled
	}
	return cType, attr, true
}

// payGemCost 先校验后扣费：铜钱 + 指定道具。
func payGemCost(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cash int64, itemType string, count int64) bool {
	st := a.State
	if cash > 0 && st.Cash < uint64(cash) {
		equipGrowthTip(a, cfg, "cashNotEnough")
		return false
	}
	if count > 0 {
		if itemType == "" || st.Items[itemType] < uint32(count) {
			equipGrowthTip(a, cfg, "gemRuneNotEnough")
			return false
		}
	}
	if count > 0 && !consumeItemCount(a, cfg, itemType, uint32(count)) {
		equipGrowthTip(a, cfg, "gemRuneNotEnough")
		return false
	}
	if cash > 0 {
		fs2server.DeductCash(st, uint64(cash))
	}
	return true
}

func gemSessionInvalid(a *fs2server.PlayerActor, cfg *proto.RpcConfig) bool {
	equipGrowthTip(a, cfg, "gemSessionInvalid")
	return false
}

// gemOldText 客户端“原有属性”控件默认字色为近黑色（#1E1E1E），
// 必须由服务端带颜色标记；颜色按极品度统一规则。
func gemOldText(cType string, attr fs2server.GemAttr, wrap bool) string {
	s := fs2server.GemAttrDetail(cType, attr)
	if wrap {
		s = fs2server.GemAttrDetailMultiLine(cType, attr)
	}
	if s == "" {
		return s
	}
	color := fs2server.GemQualityColor(fs2server.GemAttrQuality(cType, attr))
	return "#c" + color + s + "#n"
}

func gemNewText(cType string, attr fs2server.GemAttr, wrap bool) string {
	s := fs2server.GemAttrDetail(cType, attr)
	if wrap {
		s = fs2server.GemAttrDetailMultiLine(cType, attr)
	}
	if s == "" {
		return s
	}
	color := fs2server.GemQualityColor(fs2server.GemAttrQuality(cType, attr))
	return "#c" + color + s + "#n"
}

// handleGemRime 1143：普通/高级结晶，生成待确认结果并发 1129。
func handleGemRime(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemRime, args, 2, 2) {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGemRime, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	pro, ok := guardInt32(a, fnServerGemRime, args, 1, 0, 1)
	if !ok {
		return false
	}
	cType, attr, ok := gemOpInstance(st, uint32(itemID))
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	cash, itemType, count := fs2server.GemRimeCost(cType, pro > 0)
	if !payGemCost(a, cfg, cash, itemType, count) {
		return false
	}
	next, ok := fs2server.RollGemAttrValue(cType, attr.AttrID, pro > 0)
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	sessionID := st.NewGemSession(fs2server.GemSession{
		ItemID: uint32(itemID), CType: cType, Kind: fs2server.GemSessionRime,
		UsePro: pro, Old: attr, New: next,
	})
	sendGemCall(a, cfg, fnClientGemRimeAttr, []interface{}{
		int32(sessionID), int32(itemID),
		gemOldText(cType, attr, false),
		gemNewText(cType, next, false),
		gemIsGood(cType, next),
	})
	log.Printf("gem_rime: uid=%d item=%d %s 品质 %d -> %d", st.UID, itemID, cType, attr.Quality, next.Quality)
	return true
}

// handleGemRimeConfirm 1146：确认结晶结果。
func handleGemRimeConfirm(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemRimeConfirm, args, 1, 1) {
		return false
	}
	if !allowDebounce(a, "gem.rime") {
		return true
	}
	sessionID, ok := guardInt32(a, fnServerGemRimeConfirm, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	s, ok := st.GetGemSession(uint32(sessionID))
	if !ok || s.Kind != fs2server.GemSessionRime {
		return gemSessionInvalid(a, cfg)
	}
	if cType, ok := GemItemByID(st, s.ItemID); !ok || cType != s.CType {
		st.DropGemSession(uint32(sessionID))
		return gemSessionInvalid(a, cfg)
	}
	st.GemAttrs[s.ItemID] = s.New
	st.DropGemSession(uint32(sessionID))
	sendGemCall(a, cfg, fnClientGemRimeSuss, []interface{}{int32(s.ItemID)})
	log.Printf("gem_rime: uid=%d item=%d 确认品质=%d", st.UID, s.ItemID, s.New.Quality)
	return true
}

// handleGemRimeMulti 1147：批量结晶，生成候选并发 1130。
func handleGemRimeMulti(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemRimeMulti, args, 2, 2) {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGemRimeMulti, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	pro, ok := guardInt32(a, fnServerGemRimeMulti, args, 1, 0, 1)
	if !ok {
		return false
	}
	cType, attr, ok := gemOpInstance(st, uint32(itemID))
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	cash, itemType, count := fs2server.GemMultiRimeCost(cType, pro > 0)
	if !payGemCost(a, cfg, cash, itemType, count) {
		return false
	}
	sessionID := st.NewGemSession(fs2server.GemSession{
		ItemID: uint32(itemID), CType: cType, Kind: fs2server.GemSessionMulti,
		UsePro: pro, Old: attr, Candidates: rollGemCandidates(cType, attr, pro > 0),
	})
	sendGemMulti(a, cfg, st, uint32(sessionID), cType, attr)
	log.Printf("gem_rime: uid=%d item=%d 批量结晶 pro=%d", st.UID, itemID, pro)
	return true
}

// rollGemCandidates 生成批量结晶候选（保持属性种类，只重随极品度）。
func rollGemCandidates(cType string, base fs2server.GemAttr, pro bool) []fs2server.GemAttr {
	rules := fs2server.EquipGrowthRulesTable()
	n := int32(10)
	if rules != nil && rules.Gem.Rime.CandidateCount > 0 {
		n = rules.Gem.Rime.CandidateCount
	}
	out := make([]fs2server.GemAttr, 0, n)
	for i := int32(0); i < n; i++ {
		c, ok := fs2server.RollGemAttrValue(cType, base.AttrID, pro)
		if !ok {
			continue
		}
		out = append(out, c)
	}
	return out
}

// sendGemMulti 发 1130：旧属性 + 候选属性串 + 品质档。
func sendGemMulti(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState,
	sessionID uint32, cType string, old fs2server.GemAttr) {
	s, ok := st.GetGemSession(sessionID)
	if !ok {
		return
	}
	values := make([]interface{}, 0, len(s.Candidates))
	levels := make([]interface{}, 0, len(s.Candidates))
	for _, c := range s.Candidates {
		values = append(values, gemNewText(cType, c, false))
		lv := c.Quality / 10
		if lv < 1 {
			lv = 1
		}
		if lv > 10 {
			lv = 10
		}
		levels = append(levels, int32(lv))
	}
	sendGemCall(a, cfg, fnClientGemRimeMulti, []interface{}{
		int32(sessionID), int32(s.ItemID), gemOldText(cType, old, false), values, levels,
	})
}

// handleGemRimeMultiSelect 1148：index=0 重掷候选，>0 选择并应用。
func handleGemRimeMultiSelect(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemRimeMultiSelect, args, 4, 4) {
		return false
	}
	sessionID, ok := guardInt32(a, fnServerGemRimeMultiSelect, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGemRimeMultiSelect, args, 1, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	index, ok := guardInt32(a, fnServerGemRimeMultiSelect, args, 2, 0, validate.MaxInt32)
	if !ok {
		return false
	}
	pro, ok := guardInt32(a, fnServerGemRimeMultiSelect, args, 3, 0, 1)
	if !ok {
		return false
	}
	s, ok := st.GetGemSession(uint32(sessionID))
	if !ok || s.Kind != fs2server.GemSessionMulti || s.ItemID != uint32(itemID) {
		return gemSessionInvalid(a, cfg)
	}
	cType, ok := GemItemByID(st, s.ItemID)
	if !ok || cType != s.CType {
		st.DropGemSession(uint32(sessionID))
		return gemSessionInvalid(a, cfg)
	}
	if index <= 0 {
		cash, itemType, count := fs2server.GemMultiRimeCost(cType, pro > 0)
		if !payGemCost(a, cfg, cash, itemType, count) {
			return false
		}
		s.Candidates = rollGemCandidates(cType, s.Old, pro > 0)
		s.UsePro = pro
		st.UpdateGemSession(s)
		sendGemMulti(a, cfg, st, uint32(sessionID), cType, s.Old)
		return true
	}
	if int(index) > len(s.Candidates) {
		return gemSessionInvalid(a, cfg)
	}
	st.GemAttrs[s.ItemID] = s.Candidates[index-1]
	st.DropGemSession(uint32(sessionID))
	sendGemCall(a, cfg, fnClientGemRimeSuss, []interface{}{int32(s.ItemID)})
	log.Printf("gem_rime: uid=%d item=%d 批量选择 idx=%d 品质=%d", st.UID, s.ItemID, index, s.Candidates[index-1].Quality)
	return true
}

// handleGemChangeAttr 1135：新系统切换属性，生成待确认结果发 1123。
func handleGemChangeAttr(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	return gemChangeAttr(st, a, args, cfg, false)
}

// handleGemRimeAdv 1144：旧系统高级结晶，发 1127。
func handleGemRimeAdv(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	return gemChangeAttr(st, a, args, cfg, true)
}

func gemChangeAttr(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, oldSys bool) bool {
	op := fnServerGemChangeAttr
	if oldSys {
		op = fnServerGemRimeAdv
	}
	if !guardArgCount(a, op, args, 1, 1) {
		return false
	}
	if !allowDebounce(a, op) {
		return true
	}
	itemID, ok := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	cType, attr, ok := gemOpInstance(st, uint32(itemID))
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	cash, itemType, count := fs2server.GemChangeAttrCost(cType, oldSys)
	if !payGemCost(a, cfg, cash, itemType, count) {
		return false
	}
	next, ok := fs2server.RollGemAttrExcluding(cType, attr.AttrID, false)
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	kind := fs2server.GemSessionChange
	clientFn := fnClientGemChangeAttr
	if oldSys {
		kind = fs2server.GemSessionAdv
		clientFn = fnClientGemRimeAdvAttr
	}
	sessionID := st.NewGemSession(fs2server.GemSession{
		ItemID: uint32(itemID), CType: cType, Kind: kind, Old: attr, New: next,
	})
	sendGemCall(a, cfg, clientFn, []interface{}{
		int32(sessionID), int32(itemID),
		gemOldText(cType, attr, true),
		gemNewText(cType, next, true),
		gemIsGood(cType, next),
	})
	log.Printf("gem_change: uid=%d item=%d %s %s -> %s", st.UID, itemID, cType, attr.AttrID, next.AttrID)
	return true
}

// handleGemChangeAttrConfirm 1136 / handleGemRimeAdvConfirm 1145：确认切换属性。
func handleGemChangeAttrConfirm(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	return gemConfirmChange(st, a, args, cfg, fs2server.GemSessionChange)
}

func handleGemRimeAdvConfirm(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	return gemConfirmChange(st, a, args, cfg, fs2server.GemSessionAdv)
}

func gemConfirmChange(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, kind uint8) bool {
	op := fnServerGemChangeAttrConf
	if kind == fs2server.GemSessionAdv {
		op = fnServerGemRimeAdvConfirm
	}
	if !guardArgCount(a, op, args, 1, 1) {
		return false
	}
	if !allowDebounce(a, op) {
		return true
	}
	sessionID, ok := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	s, ok := st.GetGemSession(uint32(sessionID))
	if !ok || s.Kind != kind {
		return gemSessionInvalid(a, cfg)
	}
	if cType, ok := GemItemByID(st, s.ItemID); !ok || cType != s.CType {
		st.DropGemSession(uint32(sessionID))
		return gemSessionInvalid(a, cfg)
	}
	st.GemAttrs[s.ItemID] = s.New
	st.DropGemSession(uint32(sessionID))
	sendGemCall(a, cfg, fnClientGemRimeAdvSuss, []interface{}{
		int32(s.ItemID), gemNewText(s.CType, s.New, true),
	})
	log.Printf("gem_change: uid=%d item=%d 确认 %s 品质=%d", st.UID, s.ItemID, s.New.AttrID, s.New.Quality)
	return true
}

// handleGemReplaceColor 1142：焕彩，随机换色并回 1126。
func handleGemReplaceColor(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerGemReplaceColor, args, 1, 1) {
		return false
	}
	itemID, ok := guardInt32(a, fnServerGemReplaceColor, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	cType, ok := GemItemByID(st, uint32(itemID))
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	nextType, ok := fs2server.RollGemColorType(cType)
	if !ok {
		equipGrowthTip(a, cfg, "gemOpInvalid")
		return false
	}
	// 焕彩后属性必须落在新颜色的属性池内；极品度百分比保持不变，按新颜色满值换算数值。
	var newAttr fs2server.GemAttr
	hasAttr := false
	attr, attrOK := st.GemAttrs[uint32(itemID)]
	if !attrOK || attr.AttrID == "" {
		if rolled, ok := fs2server.GemAttrFallbackBag(cType, uint32(itemID)); ok {
			attr, attrOK = rolled, true
		}
	}
	if attrOK {
		quality := fs2server.GemAttrQuality(cType, attr)
		attrID := attr.AttrID
		if !fs2server.GemAttrPoolContains(nextType, attrID) {
			attrID = fs2server.RandomGemAttrID(nextType, "")
		}
		if attrID != "" {
			if na, ok := fs2server.GemAttrWithQuality(nextType, attrID, quality); ok {
				newAttr, hasAttr = na, true
			}
		}
	}
	if !hasAttr {
		if na, ok := fs2server.RandomGemAttr(nextType); ok {
			newAttr, hasAttr = na, true
		}
	}
	cash, itemType, count := fs2server.GemReplaceColorCost(cType)
	if !payGemCost(a, cfg, cash, itemType, count) {
		return false
	}
	st.GemItems[uint32(itemID)] = nextType
	if hasAttr {
		st.GemAttrs[uint32(itemID)] = newAttr
	}
	if slot := st.GemSlots[uint32(itemID)]; slot > 0 && st.SlotIndex != nil {
		if ref, ok := st.SlotIndex[slot]; ok && ref.InstID == uint32(itemID) {
			ref.CType = nextType
			st.SlotIndex[slot] = ref
		}
	}
	sendGemCall(a, cfg, fnClientGemReplaceColor, []interface{}{int32(itemID), nextType})
	log.Printf("gem_color: uid=%d item=%d %s -> %s", st.UID, itemID, cType, nextType)
	return true
}

func gemIsGood(cType string, attr fs2server.GemAttr) int32 {
	if fs2server.GemIsGoodQuality(fs2server.GemAttrQuality(cType, attr)) {
		return 1
	}
	return 0
}

func sendGemCall(a *fs2server.PlayerActor, cfg *proto.RpcConfig, name string, values []interface{}) {
	if cfg == nil {
		return
	}
	fi := cfg.ByName(name)
	if fi == nil {
		log.Printf("gem_ops: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, cfg, fi.ID, values); err != nil {
		log.Printf("gem_ops: 发送 %s 失败: %v", name, err)
	}
}

// RegisterGemOpHandlers 注册宝石结晶/切换属性/焕彩协议。
func RegisterGemOpHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("gem_ops: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}
	reg(fnServerGemRime, handleGemRime)
	reg(fnServerGemRimeConfirm, handleGemRimeConfirm)
	reg(fnServerGemRimeMulti, handleGemRimeMulti)
	reg(fnServerGemRimeMultiSelect, handleGemRimeMultiSelect)
	reg(fnServerGemChangeAttr, handleGemChangeAttr)
	reg(fnServerGemChangeAttrConf, handleGemChangeAttrConfirm)
	reg(fnServerGemRimeAdv, handleGemRimeAdv)
	reg(fnServerGemRimeAdvConfirm, handleGemRimeAdvConfirm)
	reg(fnServerGemReplaceColor, handleGemReplaceColor)
}
