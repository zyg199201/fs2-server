package handlers

// bag.go —— 背包协议（376/377/378/379/381/382/384/858）。
//
// 统一原则：先校验后修改，任何校验失败不回包、不写状态；成功必须发对应
// 365/366/367/369，客户端以回包为准。

import (
	itembag "fs2server/internal/bag"
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
	"log"

	"fs2server"
)

const (
	bagActMovePage = iota // 376
	bagActDel             // 377
	bagActInfo            // 378
	bagActMove            // 379
	bagActSplit           // 381
	bagActTips            // 382
	bagActLock            // 384
	bagActSell            // 858
)

type bagHandler struct {
	cfg    *proto.RpcConfig
	action int
}

// RegisterBagHandlers 注册背包相关 C2S 协议。
func RegisterBagHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	items := []struct {
		fn     string
		action int
	}{
		{"rpc_server_item_bagmove", bagActMovePage},
		{"rpc_server_item_del", bagActDel},
		{"rpc_server_item_info", bagActInfo},
		{"rpc_server_item_move", bagActMove},
		{"rpc_server_item_split", bagActSplit},
		{"rpc_server_item_tips_req", bagActTips},
		{"rpc_server_set_itemlock", bagActLock},
		{"rpc_server_product_sell", bagActSell},
	}
	for _, it := range items {
		fi := cfg.ByName(it.fn)
		if fi == nil {
			log.Printf("bag: rpc.cfg 缺 %s", it.fn)
			continue
		}
		dispatch[fi.ID] = bagHandler{cfg: cfg, action: it.action}
	}
}

func (h bagHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	switch h.action {
	case bagActMovePage:
		h.handleMovePage(a, args)
	case bagActDel:
		h.handleDel(a, args)
	case bagActInfo:
		h.handleInfo(a, args)
	case bagActMove:
		h.handleMove(a, args)
	case bagActSplit:
		h.handleSplit(a, args)
	case bagActTips:
		h.handleTips(a, args)
	case bagActLock:
		h.handleLock(a, args)
	case bagActSell:
		h.handleSell(a, args)
	}
}

// bagCurrentRef 按实例 id 找栏位与引用。
func bagCurrentRef(st *fs2server.PlayerState, instID uint32) (int32, fs2server.BagRef, bool) {
	if stack := st.FindStack(instID); stack != nil && stack.Slot > 0 {
		return stack.Slot, fs2server.BagRef{Kind: fs2server.BagRefStack, CType: stack.CType, InstID: instID}, true
	}
	if cType, ok := st.GemItems[instID]; ok && cType != "" {
		if slot := st.GemSlots[instID]; slot > 0 {
			return slot, fs2server.BagRef{Kind: fs2server.BagRefGem, CType: cType, InstID: instID}, true
		}
	}
	if inst, ok := st.EquipInstances[instID]; ok && inst.Bag > 0 {
		if slot := st.BagSlotOfPos(inst.Bag, inst.Pos); slot > 0 {
			return slot, fs2server.BagRef{Kind: fs2server.BagRefEquip, CType: inst.Type, InstID: instID}, true
		}
	}
	// 旧装备（GE/BE/PE/OE/BT/PT）与新版装备同样占格，但存在 LegacyEquipInstances 里。
	// 漏了这一支会让它们在服务端"隐形"：客户端整理 / 拖动连发的 379 全部命中
	// 「物品不存在」，表现为整理后仍有若干空格怎么也挪不过去（2026-12-13 真机复现）。
	if inst, ok := st.LegacyEquipInstances[instID]; ok && inst.Bag > 0 {
		if slot := st.BagSlotOfPos(inst.Bag, inst.Pos); slot > 0 {
			return slot, fs2server.BagRef{Kind: fs2server.BagRefLegacyEquip, CType: inst.Type, InstID: instID}, true
		}
	}
	return 0, fs2server.BagRef{}, false
}

func bagLocked(st *fs2server.PlayerState, instID uint32) bool {
	return st.ItemLocks[instID] != 0
}

// sendItemMove 369 rpc_client_item_move(itemId, item_move_t)。
func sendItemMove(a *fs2server.PlayerActor, cfg *proto.RpcConfig, instID uint32,
	fromBag, fromPos, toBag, toPos int32) {
	if cfg == nil {
		return
	}
	fi := cfg.ByName("rpc_client_item_move")
	if fi == nil {
		return
	}
	// 369 只有一个 item_move_t 参数（iItemId 在结构体内）。
	if err := Send(a, cfg, fi.ID, []interface{}{
		map[string]interface{}{
			"iItemId":  int32(instID),
			"pos_from": map[string]interface{}{"iBag": fromBag, "iPos": fromPos},
			"pos_to":   map[string]interface{}{"iBag": toBag, "iPos": toPos},
		},
	}); err != nil {
		log.Printf("bag: uid=%d 369 发包失败: %v", a.State.UID, err)
	}
}

// 376 移动到另一页。
func (h bagHandler) handleMovePage(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 3, 3); err != nil {
		rejectErr(a, "bag.move_page", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.move_page", err)
		return
	}
	fromBag, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.move_page", err)
		return
	}
	toBag, err := validate.Int32(args, 2, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.move_page", err)
		return
	}
	st.NormalizeBag()
	slot, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 376 物品不存在 inst=%d", st.UID, instID)
		return
	}
	if bagLocked(st, ref.InstID) {
		log.Printf("bag: uid=%d 376 物品已锁定 inst=%d", st.UID, instID)
		return
	}
	curBag, curPos := st.BagPagePos(slot)
	if fromBag != curBag {
		log.Printf("bag: uid=%d 376 来源页不符 inst=%d from=%d cur=%d", st.UID, instID, fromBag, curBag)
		return
	}
	maxPages := int32(4)
	if rules := itembag.BagRule(); rules != nil {
		maxPages = rules.MaxPages
	}
	if toBag < 1 || toBag > maxPages || toBag == curBag {
		return
	}
	newSlot, ok := st.AllocateSlot(toBag)
	if !ok {
		log.Printf("bag: uid=%d 376 目标页已满 toBag=%d inst=%d", st.UID, toBag, instID)
		return
	}
	if !st.MoveSlot(slot, newSlot) {
		return
	}
	toB, toP := st.BagPagePos(newSlot)
	sendItemMove(a, h.cfg, ref.InstID, curBag, curPos, toB, toP)
}

// 377 丢弃 / 宝石拆解。
func (h bagHandler) handleDel(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "bag.del", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.del", err)
		return
	}
	st.NormalizeBag()
	slot, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 377 物品不存在 inst=%d", st.UID, instID)
		return
	}
	if bagLocked(st, ref.InstID) {
		log.Printf("bag: uid=%d 377 物品已锁定 inst=%d", st.UID, instID)
		return
	}
	if itembag.ItemCannotDrop(ref.CType) {
		log.Printf("bag: uid=%d 377 物品不可丢弃 cType=%s", st.UID, ref.CType)
		return
	}

	switch ref.Kind {
	case fs2server.BagRefStack:
		sendItemDel(a, h.cfg, ref.InstID)
		st.FreeSlot(slot)
		for i := range st.BagStacks {
			if st.BagStacks[i].InstID == ref.InstID {
				fs2server.RemoveBagStackAt(st, i)
				break
			}
		}
		st.SyncItemTotals()
	case fs2server.BagRefGem:
		decomposeGem(a, h.cfg, st, uint32(instID), ref.CType, slot)
	case fs2server.BagRefEquip:
		sendItemDel(a, h.cfg, ref.InstID)
		st.FreeSlot(slot)
		delete(st.EquipInstances, ref.InstID)
	case fs2server.BagRefLegacyEquip:
		sendItemDel(a, h.cfg, ref.InstID)
		st.FreeSlot(slot)
		delete(st.LegacyEquipInstances, ref.InstID)
	}
}

// decomposeGem 把宝石删除并按等级发放结晶符文；先校验空位，失败不删除。
func decomposeGem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState,
	instID uint32, cType string, slot int32) bool {
	gem, _ := fs2server.EquipGemItem(cType)
	count := int32(1)
	if rules := itembag.BagRule(); rules != nil && len(rules.GemDecompose.CountByLevel) > 0 {
		// 客户端 BAOSHI_EXCHANGE_ITEM_SET 是 1 起始的数组，level=1 对应第 0 项。
		idx := int(gem.Level) - 1
		if idx >= 0 && idx < len(rules.GemDecompose.CountByLevel) {
			count = rules.GemDecompose.CountByLevel[idx]
		}
	}
	if count < 1 {
		count = 1
	}
	result := "ZH00118"
	if rules := itembag.BagRule(); rules != nil && rules.GemDecompose.ResultCType != "" {
		result = rules.GemDecompose.ResultCType
	}
	max := itembag.ItemMaxStack(result)
	if max == 0 {
		max = 1
	}
	need := int32((uint32(count) + max - 1) / max)
	if !st.HasFreeSlots(need) {
		log.Printf("bag: uid=%d 拆解宝石背包已满 cType=%s need=%d", st.UID, cType, need)
		return false
	}
	delete(st.GemItems, instID)
	delete(st.GemSlots, instID)
	delete(st.GemAttrs, instID)
	st.FreeSlot(slot)
	sendItemDel(a, cfg, instID)
	if err := GrantItem(a, cfg, result, uint32(count)); err != nil {
		// 回滚：把宝石放回原栏位。
		log.Printf("bag: uid=%d 拆解发放失败，回滚宝石 %s: %v", st.UID, cType, err)
		st.GemItems[instID] = cType
		st.GemSlots[instID] = slot
		if st.SlotIndex != nil {
			st.SlotIndex[slot] = fs2server.BagRef{Kind: fs2server.BagRefGem, CType: cType, InstID: instID}
		}
		return false
	}
	return true
}

// 378 查询物品详情 → 368 item_short_info_t{cType,tips}。
func (h bagHandler) handleInfo(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "bag.info", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.info", err)
		return
	}
	_, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 378 物品不存在 inst=%d", st.UID, instID)
		return
	}
	var tips string
	if ref.Kind == fs2server.BagRefGem {
		attr, ok := st.GemAttrs[ref.InstID]
		if !ok || attr.AttrID == "" {
			if rolled, ok := fs2server.GemAttrFallbackBag(ref.CType, ref.InstID); ok {
				attr = rolled
				st.GemAttrs[ref.InstID] = rolled
			}
		}
		tips = fs2server.GemAttrTips(ref.CType, attr)
		if tips == "" {
			if rolled, ok := fs2server.GemAttrFallbackBag(ref.CType, ref.InstID); ok {
				st.GemAttrs[ref.InstID] = rolled
				tips = fs2server.GemAttrTips(ref.CType, rolled)
			}
		}
	}
	if tips == "" {
		meta, ok := itembag.ItemMetaOf(ref.CType)
		if !ok {
			log.Printf("bag: uid=%d 378 物品配置缺失 cType=%s", st.UID, ref.CType)
			return
		}
		tips = meta.Desc
		if tips == "" {
			tips = meta.Name
		}
	}
	if fi := h.cfg.ByName("rpc_client_item_info"); fi != nil {
		_ = Send(a, h.cfg, fi.ID, []interface{}{
			map[string]interface{}{"cType": ref.CType, "tips": tips},
		})
	}
}

// 379 精确栏位移动/交换。
func (h bagHandler) handleMove(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	// rpc.cfg:379 是 (ctx, item_move_t)，客户端正常只发 1 个值：item_move_t（内部已含 iItemId）。
	// 旧代码按 2 个参数取 args[1]，整理背包连发 379 时会越界 panic 打崩进程。
	// 这里同时兼容历史两参形态，但所有字段均走严格校验。
	move, _, err := parseBagMoveArgs(args)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	instID, err := validate.FieldInt32(move, "iItemId", 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	fromPosMap, err := validate.FieldMap(move, "pos_from")
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	toPosMap, err := validate.FieldMap(move, "pos_to")
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	fromBag, err := validate.FieldInt32(fromPosMap, "iBag", 1, 4)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	fromPos, err := validate.FieldInt32(fromPosMap, "iPos", 1, 10000)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	toBag, err := validate.FieldInt32(toPosMap, "iBag", 1, 4)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	toPos, err := validate.FieldInt32(toPosMap, "iPos", 1, 10000)
	if err != nil {
		rejectErr(a, "bag.move", err)
		return
	}
	st.NormalizeBag()
	slot, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 379 物品不存在 inst=%d", st.UID, instID)
		return
	}
	curBag, curPos := st.BagPagePos(slot)
	if fromBag != curBag || fromPos != curPos {
		// 客户端「整理背包」会按自己的模拟顺序连发 379，遇到物品互换时
		// 个别条目的来源位置与服务端已应用后的状态会差一格。这里不拒绝，
		// 以服务端当前记录的位置为源继续移动到目标，避免整理只生效一半。
		log.Printf("bag: uid=%d 379 来源不符(按当前位置继续) inst=%d from=%d/%d cur=%d/%d",
			st.UID, instID, fromBag, fromPos, curBag, curPos)
	}
	if bagLocked(st, ref.InstID) {
		log.Printf("bag: uid=%d 379 源物品已锁定 inst=%d", st.UID, instID)
		return
	}
	toSlot := st.BagSlotOfPos(toBag, toPos)
	if toSlot <= 0 || toSlot == slot {
		return
	}
	if target, occupied := st.SlotIndex[toSlot]; occupied && bagLocked(st, target.InstID) {
		log.Printf("bag: uid=%d 379 目标物品已锁定 inst=%d", st.UID, target.InstID)
		return
	}
	var moved bool
	target, occupied := st.SlotIndex[toSlot]
	if occupied {
		moved = st.SwapSlot(slot, toSlot)
	} else {
		moved = st.MoveSlot(slot, toSlot)
	}
	if !moved {
		return
	}
	sendItemMove(a, h.cfg, ref.InstID, curBag, curPos, toBag, toPos)
	// 目标格被占用时是交换：被换到源格的物品也要通知客户端，
	// 否则客户端只更新了移动物品，交换方位置会与服务端越差越远。
	if occupied {
		sendItemMove(a, h.cfg, target.InstID, toBag, toPos, curBag, curPos)
	}
}

// 381 拆分叠加物品。
func (h bagHandler) handleSplit(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "bag.split", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.split", err)
		return
	}
	count, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.split", err)
		return
	}
	if !a.RequestGuard().AllowDebounce(st.UID, "bag.split") {
		reject(a, "bag.split", "duplicate request within debounce window")
		return
	}
	st.NormalizeBag()
	stack := st.FindStack(uint32(instID))
	if stack == nil {
		log.Printf("bag: uid=%d 381 物品不存在或不可拆分 inst=%d", st.UID, instID)
		return
	}
	if bagLocked(st, stack.InstID) {
		log.Printf("bag: uid=%d 381 物品已锁定 inst=%d", st.UID, instID)
		return
	}
	if int32(stack.Amount) <= count {
		log.Printf("bag: uid=%d 381 拆分数量非法 inst=%d amount=%d count=%d",
			st.UID, instID, stack.Amount, count)
		return
	}
	if !st.HasFreeSlots(1) {
		log.Printf("bag: uid=%d 381 背包已满，无法拆分 inst=%d", st.UID, instID)
		return
	}
	slot, ok := st.AllocateSlot(0)
	if !ok {
		return
	}
	stack.Amount -= uint32(count)
	sendItemAmount(a, h.cfg, stack.InstID, stack.Amount)
	newID := st.NewBagInstanceID()
	cType := stack.CType
	fs2server.AppendBagStack(st, fs2server.BagStack{
		InstID: newID,
		CType:  cType,
		Amount: uint32(count),
		Slot:   slot,
	})
	st.SlotIndex[slot] = fs2server.BagRef{Kind: fs2server.BagRefStack, CType: cType, InstID: newID}
	bag, pos := st.BagPagePos(slot)
	if fi := h.cfg.ByName("rpc_client_item_add"); fi != nil {
		_ = Send(a, h.cfg, fi.ID, []interface{}{
			map[string]interface{}{
				"posinfo": map[string]interface{}{"iBag": bag, "iPos": pos},
				"iteminfo": map[string]interface{}{
					"iItemId":   int32(newID),
					"cType":     cType,
					"iAmount":   count,
					"iLockType": int32(st.ItemLocks[newID]),
					"iOwner":    int32(st.UID),
				},
			},
		})
	}
	st.SyncItemTotals()
}

// 382 请求物品提示 → 373 rpc_client_item_tips(item_id, tips)。
func (h bagHandler) handleTips(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "bag.tips", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.tips", err)
		return
	}
	_, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 382 物品不存在 inst=%d", st.UID, instID)
		return
	}
	var tips string
	if ref.Kind == fs2server.BagRefGem {
		attr, ok := st.GemAttrs[ref.InstID]
		if !ok || attr.AttrID == "" {
			if rolled, ok := fs2server.GemAttrFallbackBag(ref.CType, ref.InstID); ok {
				attr = rolled
				st.GemAttrs[ref.InstID] = rolled
			}
		}
		tips = fs2server.GemAttrTips(ref.CType, attr)
		if tips == "" {
			if rolled, ok := fs2server.GemAttrFallbackBag(ref.CType, ref.InstID); ok {
				st.GemAttrs[ref.InstID] = rolled
				tips = fs2server.GemAttrTips(ref.CType, rolled)
			}
		}
	}
	if tips == "" {
		meta, ok := itembag.ItemMetaOf(ref.CType)
		if !ok {
			return
		}
		tips = meta.Desc
		if tips == "" {
			tips = meta.Name
		}
	}
	if fi := h.cfg.ByName("rpc_client_item_tips"); fi != nil {
		_ = Send(a, h.cfg, fi.ID, []interface{}{instID, tips})
	}
}

// 384 锁定/解锁。协议只有 iLockType/iLockValue，没有物品 id；客户端当前无入口，
// 这里仅做参数兼容与日志，不修改任何物品。
func (h bagHandler) handleLock(a *fs2server.PlayerActor, args []interface{}) {
	// 384 正常带 1 个 lock 结构；截断包不能直接下标。
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "bag.lock", err)
		return
	}
	m, err := validate.Map(args, 0)
	if err != nil {
		rejectErr(a, "bag.lock", err)
		return
	}
	lockType, err := validate.FieldInt32(m, "iLockType", 0, 1)
	if err != nil {
		rejectErr(a, "bag.lock", err)
		return
	}
	lockValue, err := validate.FieldInt32(m, "iLockValue", 0, 1)
	if err != nil {
		rejectErr(a, "bag.lock", err)
		return
	}
	if lockType != 1 {
		reject(a, "bag.lock", "invalid lock type")
		return
	}
	log.Printf("bag: uid=%d 384 客户端无物品 id，忽略锁定请求 value=%d", a.State.UID, lockValue)
}

// 858 NPC 商店出售。
func (h bagHandler) handleSell(a *fs2server.PlayerActor, args []interface{}) {
	st := a.State
	if err := validate.ArgCount(args, 4, 4); err != nil {
		rejectErr(a, "bag.sell", err)
		return
	}
	instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.sell", err)
		return
	}
	count, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.sell", err)
		return
	}
	npcID, err := validate.Int32(args, 2, 0, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.sell", err)
		return
	}
	sectionID, err := validate.Int32(args, 3, 0, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "bag.sell", err)
		return
	}
	if !a.RequestGuard().AllowDebounce(st.UID, "bag.sell") {
		reject(a, "bag.sell", "duplicate request within debounce window")
		return
	}
	st.NormalizeBag()
	_, ref, found := bagCurrentRef(st, uint32(instID))
	if !found {
		log.Printf("bag: uid=%d 858 物品不存在 inst=%d", st.UID, instID)
		return
	}
	if bagLocked(st, ref.InstID) {
		log.Printf("bag: uid=%d 858 物品已锁定 inst=%d", st.UID, instID)
		return
	}
	if itembag.ItemCannotDrop(ref.CType) {
		log.Printf("bag: uid=%d 858 物品不可出售 cType=%s", st.UID, ref.CType)
		return
	}
	amount := int32(1)
	if stack := st.FindStack(ref.InstID); stack != nil {
		amount = int32(stack.Amount)
	}
	if count > amount {
		log.Printf("bag: uid=%d 858 数量越界 inst=%d count=%d amount=%d", st.UID, instID, count, amount)
		return
	}
	if !fs2server.NPCShopSectionExists(sectionID) {
		log.Printf("bag: uid=%d 858 商店分店不存在 npc=%d section=%d cType=%s",
			st.UID, npcID, sectionID, ref.CType)
		return
	}
	price, priceType, ok := itembag.ItemPrice(ref.CType)
	if !ok || price == 0 || priceType == 2 {
		log.Printf("bag: uid=%d 858 物品无出售价格 cType=%s priceType=%d", st.UID, ref.CType, priceType)
		return
	}
	total := uint64(price) * uint64(count)
	switch priceType {
	case 0:
		fs2server.AddCash(st, total)
	case 1:
		log.Printf("bag: uid=%d 858 功勋货币暂未实现 cType=%s", st.UID, ref.CType)
		return
	default:
		return
	}
	if err := ConsumeInst(a, h.cfg, ref.InstID, uint32(count)); err != nil {
		fs2server.DeductCash(st, total)
		log.Printf("bag: uid=%d 858 扣除物品失败: %v", st.UID, err)
		return
	}
	sendEquipAttrs(a, st)
	SaveAfter(a)
	log.Printf("bag: uid=%d 858 出售 %s x%d 收入=%d 余额=%d", st.UID, ref.CType, count, total, st.Cash)
}

// mapInt32 取结构体字段的 int32 值。
func mapInt32(m map[string]interface{}, key string) int32 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int32:
		return v
	case int64:
		return int32(v)
	case float64:
		return int32(v)
	}
	return 0
}

// structPos 取 item_pos_t 的 iBag/iPos。
func structPos(m map[string]interface{}, key string) (int32, int32) {
	sub, ok := m[key].(map[string]interface{})
	if !ok {
		return 0, 0
	}
	return mapInt32(sub, "iBag"), mapInt32(sub, "iPos")
}
