package fs2server

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
)

// gmbag.go —— GM 背包增删改端点（POST /api/player/bag）。
//
// 与 handlers.GrantItem 的区别：GrantItem 在改状态的同时直接给 actor 发 365/366/367，
// 只能在线用。GM 背包写要支持离线（§5.5 ✅），所以这里只改 BagStacks，把推帧交给
// GmApply：在线路径对改前快照算 diff 自动发增量（Add→365、Upd→366、Del→367），
// 离线路径只落盘，下次登录全量回放。
//
// 只处理普通堆（BagStacks）。宝石/装备实例需要客户端绑定（§5.5 ❌），一律拒绝。

// gmBagRequest 是 POST /api/player/bag 的请求体。
//
//	op=add：cType + amount（并入未满同类堆，否则开新堆）。
//	op=remove：按 instId 扣，或按 cType+amount 扣（slot 小的堆优先）。
//	op=set：把 instId（或 cType）那一堆的数量设为 amount；amount=0 表示删除。
type gmBagRequest struct {
	UID    uint32 `json:"uid"`
	Op     string `json:"op"`
	CType  string `json:"cType"`
	Amount uint64 `json:"amount"`
	InstID uint32 `json:"instId"`
	Slot   int32  `json:"slot"`
}

// RegisterGmBagHTTP 把背包端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (s *Server) RegisterGmBagHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/bag", s.gmAuthWrap(s.gmHandlePlayerBag))
}

// gmHandlePlayerBag 处理背包增删改，统一走 GmApply（战斗守卫 / 审计 / 备份兜底）。
func (s *Server) gmHandlePlayerBag(w http.ResponseWriter, r *http.Request) {
	var req gmBagRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	if req.Amount > 0xffffffff {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "数量单次上限 4294967295")
		return
	}
	amount := uint32(req.Amount)
	if req.Op != "set" && amount == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "amount 必须 > 0（set 可用 0 表示删除）")
		return
	}

	var fn func(s *Server, a *PlayerActor, st *PlayerState) error
	var okDetail string
	switch req.Op {
	case "add":
		if req.CType == "" {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "add 需要 cType")
			return
		}
		okDetail = fmt.Sprintf("已加入 %s x%d", req.CType, amount)
		fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmBagAdd(st, req.CType, amount)
		}
	case "remove":
		if req.InstID == 0 && req.CType == "" {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "remove 需要 instId 或 cType")
			return
		}
		okDetail = fmt.Sprintf("已移除 %s x%d", req.CType, amount)
		fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			if req.InstID != 0 {
				return gmBagRemoveByInst(st, req.InstID, amount)
			}
			return gmBagRemoveByCType(st, req.CType, amount)
		}
	case "set":
		if req.InstID == 0 && req.CType == "" && req.Slot <= 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set 需要 instId / cType / slot 之一")
			return
		}
		okDetail = fmt.Sprintf("已把 %s 设为 x%d", req.CType, amount)
		fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmBagSet(st, req.CType, req.InstID, req.Slot, amount)
		}
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 add / remove / set）")
		return
	}

	res, err := s.GmApply(gmApply{
		UID:          req.UID,
		Op:           "bag_" + req.Op,
		AllowOffline: true, // §5.5：背包支持离线写
		Push:         []string{"bag"},
		Fn:           fn,
	})
	s.gmOpRespond(w, res, err, okDetail)
}

// ---- 纯状态改动函数（不推帧、不落盘；由 GmApply 统一 Normalize + 落盘） ----

// gmBagAdd 加入物品：优先并入未满同类堆，其次开新堆；空位不足整体失败。
func gmBagAdd(st *PlayerState, cType string, amount uint32) error {
	if st == nil || cType == "" || amount == 0 {
		return errors.New("参数非法")
	}
	st.NormalizeBag()
	max := ItemMaxStack(cType)
	if max == 0 {
		max = 1
	}

	// 先算要开几个新堆，空位不足直接失败，不改任何状态。
	mergeCap := uint32(0)
	for i := range st.BagStacks {
		s := &st.BagStacks[i]
		if s.CType == cType && s.Amount < max {
			mergeCap += max - s.Amount
		}
	}
	var newStacks int32
	if amount > mergeCap {
		left := amount - mergeCap
		newStacks = int32((left + max - 1) / max)
	}
	if newStacks > 0 && !st.HasFreeSlots(newStacks) {
		return fmt.Errorf("背包已满，无法加入 %s x%d", cType, amount)
	}

	remaining := amount
	// 并入未满堆（按 slot 升序，客户端看到稳定的数量变化）。
	order := make([]int, 0, len(st.BagStacks))
	for i := range st.BagStacks {
		order = append(order, i)
	}
	sort.Slice(order, func(i, j int) bool { return st.BagStacks[order[i]].Slot < st.BagStacks[order[j]].Slot })
	for _, i := range order {
		if remaining == 0 {
			break
		}
		s := &st.BagStacks[i]
		if s.CType != cType || s.Amount >= max {
			continue
		}
		add := max - s.Amount
		if add > remaining {
			add = remaining
		}
		s.Amount += add
		remaining -= add
	}
	// 开新堆。
	for remaining > 0 {
		slot, ok := st.AllocateSlot(0)
		if !ok {
			st.SyncItemTotals()
			return fmt.Errorf("背包已满，无法加入 %s", cType)
		}
		n := remaining
		if n > max {
			n = max
		}
		instID := st.NewBagInstanceID()
		st.BagStacks = append(st.BagStacks, BagStack{
			InstID: instID, CType: cType, Amount: n, Slot: slot,
		})
		st.SlotIndex[slot] = BagRef{Kind: BagRefStack, CType: cType, InstID: instID}
		remaining -= n
	}
	st.SyncItemTotals()
	return nil
}

// gmBagRemoveByCType 按 cType 扣减（slot 小的堆优先）；扣空删除堆。
func gmBagRemoveByCType(st *PlayerState, cType string, amount uint32) error {
	if st == nil || cType == "" || amount == 0 {
		return errors.New("参数非法")
	}
	st.NormalizeBag()
	var total uint32
	for _, s := range st.BagStacks {
		if s.CType == cType {
			total += s.Amount
		}
	}
	if total < amount {
		return fmt.Errorf("物品不足: %s 需要 %d 现有 %d", cType, amount, total)
	}
	remaining := amount
	for remaining > 0 {
		idx := -1
		for i := range st.BagStacks {
			s := st.BagStacks[i]
			if s.CType != cType || s.Amount == 0 {
				continue
			}
			if idx == -1 || s.Slot < st.BagStacks[idx].Slot {
				idx = i
			}
		}
		if idx == -1 {
			break
		}
		s := &st.BagStacks[idx]
		if s.Amount <= remaining {
			remaining -= s.Amount
			st.FreeSlot(s.Slot)
			st.BagStacks = append(st.BagStacks[:idx], st.BagStacks[idx+1:]...)
			continue
		}
		s.Amount -= remaining
		remaining = 0
	}
	st.SyncItemTotals()
	return nil
}

// gmBagRemoveByInst 按 instId 扣减；扣空删除堆。
func gmBagRemoveByInst(st *PlayerState, instID uint32, amount uint32) error {
	if st == nil || instID == 0 || amount == 0 {
		return errors.New("参数非法")
	}
	st.NormalizeBag()
	for i := range st.BagStacks {
		s := &st.BagStacks[i]
		if s.InstID != instID {
			continue
		}
		if s.Amount < amount {
			return fmt.Errorf("物品数量不足: inst=%d 需要 %d 现有 %d", instID, amount, s.Amount)
		}
		if s.Amount == amount {
			st.FreeSlot(s.Slot)
			st.BagStacks = append(st.BagStacks[:i], st.BagStacks[i+1:]...)
		} else {
			s.Amount -= amount
		}
		st.SyncItemTotals()
		return nil
	}
	return fmt.Errorf("物品不存在或不是普通物品堆: inst=%d", instID)
}

// gmBagSet 设定某堆的绝对数量；amount=0 删除该堆。
func gmBagSet(st *PlayerState, cType string, instID uint32, slot int32, amount uint32) error {
	if st == nil {
		return errors.New("参数非法")
	}
	st.NormalizeBag()
	idx := -1
	for i := range st.BagStacks {
		s := &st.BagStacks[i]
		if instID != 0 && s.InstID == instID {
			idx = i
			break
		}
		if instID == 0 && slot > 0 && s.Slot == slot {
			idx = i
			break
		}
		if instID == 0 && slot <= 0 && cType != "" && s.CType == cType {
			idx = i
			break
		}
	}
	if idx == -1 {
		return errors.New("目标物品不存在或不是普通物品堆")
	}
	s := &st.BagStacks[idx]
	if amount == 0 {
		st.FreeSlot(s.Slot)
		st.BagStacks = append(st.BagStacks[:idx], st.BagStacks[idx+1:]...)
	} else {
		max := ItemMaxStack(s.CType)
		if max == 0 {
			max = 1
		}
		if amount > max {
			return fmt.Errorf("单堆上限 %d，无法设为 %d（请分堆或减小数量）", max, amount)
		}
		s.Amount = amount
	}
	st.SyncItemTotals()
	return nil
}
