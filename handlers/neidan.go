package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/neidan.go 是内丹模块 12 条 C2S（fid 1533-1544）的 handler 与 S2C 回包。
//
// wire 口径与 T3 法宝 / T4 召唤一致：rpc.cfg 的 ArgList[0] 是 ctx 占位、
// ArgList[1] 是第一个 arg_type 条目（客户端 C2S 代理和 S2C 分发都只遍历
// ArgList[2:]），所以 proto.PackCall 要求 len(values) == arg_count-1。
// 本模块 12 条 C2S 的 ArgList[1] 都是 arg_type:3（ctx），上线参数从 ArgList[2] 起：
//   1533/1534/1535/1538/1539 无参数；
//   1536 [内丹id, owner_id, idx]；1537/1540/1541/1542/1544 各 1 参；
//   1543 [内丹id, summon_id]。
//
// S2C 参数个数同样按 arg_count-1（逐个对过 embed/rpc.cfg:6186-6236）：
//   1518 add / 1522 del / 1525 lianhua_cnt / 1527 pack_size / 1530 up_info → 2 值；
//   1523 get_new_neidan / 1524 lianhua_cash / 1526 lianhua_step /
//   1520 can_auto_lianhua / 1528 put_on_summ / 1531 zhaohuan_result → 1 值；
//   1519 buy_lianhua_info → 3 值。
//
// 重点 wire（已从客户端 net/summon.lua.dec + 抓包取证）：
//   1541 pack_info [owner_id:int32，英雄=-1，灵兽=summon_id] → 1530 up_info
//       = neidan_id:int32 + struct237 neidan_attr_t 数组(-1)；
//   1536 drag [内丹id, owner_id, idx] → 改 NeidanSlot.OwnerID/Pos，回 1530；
//   1544 zhaohuan [flag:int32] → 生成新 NeidanSlot，回 1523 struct70 标量。
//
// struct70 neidan_t（rpc.cfg:359-364）= {id, iPos, sType:string, iExp, iLevel}；
// struct237 neidan_attr_t（rpc.cfg:1250-1252）= {iKey, iValue}。
//
// 老档 NeidanPack 可能为空，所有 handler 只读快照/补建实例，绝不返回裸 nil 指针。
// 属性/经验/费用/概率等没有服务端配置表，统一用客户端面板里的确定性默认值，
// 并标注「待真机调」；不臆造概率表或随机结果。

const (
	fnClientNeidanAdd             = "rpc_client_neidan_add"
	fnClientNeidanBuyLianhuaInfo  = "rpc_client_neidan_buy_lianhua_info"
	fnClientNeidanCanAutoLianhua  = "rpc_client_neidan_can_auto_lianhua"
	fnClientNeidanCanZhaohuan     = "rpc_client_neidan_can_zhaohuan"
	fnClientNeidanDel             = "rpc_client_neidan_del"
	fnClientNeidanGetNewNeidan    = "rpc_client_neidan_get_new_neidan"
	fnClientNeidanLianhuaCash     = "rpc_client_neidan_lianhua_cash"
	fnClientNeidanLianhuaCnt      = "rpc_client_neidan_lianhua_cnt"
	fnClientNeidanLianhuaStep     = "rpc_client_neidan_lianhua_step"
	fnClientNeidanPackSize        = "rpc_client_neidan_pack_size"
	fnClientNeidanPutOnSumm       = "rpc_client_neidan_put_on_summ"
	fnClientNeidanShowLianhuaBtn  = "rpc_client_neidan_show_lianhua_btn"
	fnClientNeidanUpInfo          = "rpc_client_neidan_up_info"
	fnClientNeidanZhaohuanResult  = "rpc_client_neidan_zhaohuan_result"
	fnClientNeidanZhaohuanYuanbao = "rpc_client_neidan_zhaohuan_yuanbao"
)

// 以下数值取客户端 summon_neidan_panel.lua.dec 的面板默认或 info_neidan_item.lua.dec
// 首个内丹 id，均为确定性占位，待真机调。
const (
	neidanDefaultTypeID   uint32 = 1
	neidanDefaultSType           = "ND01001"
	neidanDefaultLevel    uint32 = 1
	neidanDefaultPackSize int32  = 8
	neidanMaxStep         int32  = 5
	neidanAttrKeyAttack   int32  = 1
	neidanAttrValue       int32  = 10
	neidanLianhuaExpGain  uint32 = 10
	neidanLianhuaCost     uint64 = 50
	neidanBuyLianhuaCash  uint64 = 20
	neidanBuyLianhuaCnt   int32  = 8
	neidanBuyLianhuaLeft  int32  = 15
	neidanZhaohuanYB      uint64 = 100 // 召唤符（flag=2）半价
)

// heroNeidanOwnerID 与客户端 summon_neidan_panel.lua.dec 的 hero_neidan_owner_id 一致。
const heroNeidanOwnerID int32 = -1

// neidanMutate 在 actor goroutine 内执行：读 st、改 st、经 hh 发 S2C。
// 状态写入一律走 actor In，handler 只投递，不跨 goroutine 直改 State。
type neidanMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler)

type neidanApplyMsg struct {
	h  neidanHandler
	fn neidanMutate
}

func (m neidanApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// neidanHandler 是 12 条 handler 共用的投递/回包出口。
type neidanHandler struct{ Cfg *proto.RpcConfig }

func (h neidanHandler) enqueue(a *fs2server.PlayerActor, fn neidanMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	select {
	case a.In <- neidanApplyMsg{h: h, fn: fn}:
	default:
		// In 满时丢弃本次操作（与其他养成 handler 一致，不阻塞网络线程）。
	}
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h neidanHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("neidan: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("neidan: pack %s err=%v", name, err)
	}
}

// neidanC2S 把「解析 + 状态变更」合成 Handler：parse 在 handler 线程解析
// wire 参数并返回纯 mutate 闭包，真正读写 State 的闭包只在 actor In 里跑。
type neidanC2S struct {
	neidanHandler
	parse func(args []interface{}) (neidanMutate, bool)
}

func (h neidanC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.parse == nil {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
		return
	}
	h.enqueue(a, fn)
}

// ---- 参数解析 ----

func neidanArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

// ---- state 辅助（只在 actor goroutine 内调用） ----

func neidanByID(st *fs2server.PlayerState, id uint32) *fs2server.NeidanSlot {
	if st == nil || id == 0 {
		return nil
	}
	for i := range st.NeidanPack {
		if st.NeidanPack[i].ID == id {
			return &st.NeidanPack[i]
		}
	}
	return nil
}

func neidanSlotAt(st *fs2server.PlayerState, ownerID, pos int32) *fs2server.NeidanSlot {
	if st == nil {
		return nil
	}
	for i := range st.NeidanPack {
		if st.NeidanPack[i].OwnerID == ownerID && st.NeidanPack[i].Pos == pos {
			return &st.NeidanPack[i]
		}
	}
	return nil
}

// neidanFirstOfOwner 返回 owner 的首个内丹；老档空包时返回 nil，调用方必须兜底。
func neidanFirstOfOwner(st *fs2server.PlayerState, ownerID int32) *fs2server.NeidanSlot {
	if st == nil {
		return nil
	}
	for i := range st.NeidanPack {
		if st.NeidanPack[i].OwnerID == ownerID {
			return &st.NeidanPack[i]
		}
	}
	return nil
}

func nextNeidanID(st *fs2server.PlayerState) uint32 {
	var max uint32
	if st != nil {
		for _, s := range st.NeidanPack {
			if s.ID > max {
				max = s.ID
			}
		}
	}
	return max + 1
}

// neidanFreePos 找 owner 名下第一个空栏位；满了就追加到末尾（容量数值待真机调）。
func neidanFreePos(st *fs2server.PlayerState, ownerID int32) int32 {
	if st != nil {
		for pos := int32(0); pos < neidanDefaultPackSize; pos++ {
			if neidanSlotAt(st, ownerID, pos) == nil {
				return pos
			}
		}
	}
	var n int32
	if st != nil {
		for _, s := range st.NeidanPack {
			if s.OwnerID == ownerID {
				n++
			}
		}
	}
	return n
}

// ensureHeroNeidan 给英雄补一个默认内丹（老档 / 首次炼化），返回可写指针。
func ensureHeroNeidan(st *fs2server.PlayerState) *fs2server.NeidanSlot {
	if st == nil {
		return nil
	}
	if s := neidanFirstOfOwner(st, heroNeidanOwnerID); s != nil {
		return s
	}
	st.NeidanPack = append(st.NeidanPack, fs2server.NeidanSlot{
		ID: nextNeidanID(st), TypeID: neidanDefaultTypeID, OwnerID: heroNeidanOwnerID,
		Pos: neidanFreePos(st, heroNeidanOwnerID), Level: neidanDefaultLevel, SType: neidanDefaultSType,
	})
	return &st.NeidanPack[len(st.NeidanPack)-1]
}

// ---- S2C 组包：数组元素统一装进 []interface{}，元素本身是 map ----

// neidanStructMap 按 rpc.cfg:359-364 的 struct70 neidan_t 字段顺序供值。
func neidanStructMap(s fs2server.NeidanSlot) map[string]interface{} {
	return map[string]interface{}{
		"id":     int32(s.ID),
		"iPos":   s.Pos,
		"sType":  s.SType,
		"iExp":   int32(s.Exp),
		"iLevel": int32(s.Level),
	}
}

// neidanAttrPairs 打包 struct237：固定攻击 +10，待真机调。
func neidanAttrPairs() []interface{} {
	return []interface{}{map[string]interface{}{
		"iKey": neidanAttrKeyAttack, "iValue": neidanAttrValue,
	}}
}

// 1530 up_info = neidan_id:int32 + struct237 数组（arg_count=3 → 2 值）。
func neidanUpValues(id uint32) []interface{} {
	return []interface{}{int32(id), neidanAttrPairs()}
}

// 1518 add = owner_id:int32 + struct70 数组（arg_count=3 → 2 值）。
func neidanAddValues(ownerID int32, slots []fs2server.NeidanSlot) []interface{} {
	list := make([]interface{}, 0, len(slots))
	for _, s := range slots {
		list = append(list, neidanStructMap(s))
	}
	return []interface{}{ownerID, list}
}

func neidanSlotsOfOwner(st *fs2server.PlayerState, ownerID int32) []fs2server.NeidanSlot {
	out := []fs2server.NeidanSlot{}
	if st == nil {
		return out
	}
	for _, s := range st.NeidanPack {
		if s.OwnerID == ownerID {
			out = append(out, s)
		}
	}
	return out
}

// 1527 pack_size = owner_id + count（arg_count=3 → 2 值）。
func neidanPackSizeValues(ownerID int32, count int32) []interface{} {
	return []interface{}{ownerID, count}
}

// 1522 del = owner_id + int32 数组（arg_count=3 → 2 值）。
func neidanDelValues(ownerID int32, ids []uint32) []interface{} {
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		list = append(list, int32(id))
	}
	return []interface{}{ownerID, list}
}

// 1519 buy_lianhua_info = cost + count + leave_buy_count（arg_count=4 → 3 值）。
func neidanBuyInfoValues() []interface{} {
	return []interface{}{int32(neidanBuyLianhuaCash), neidanBuyLianhuaCnt, neidanBuyLianhuaLeft}
}

// ---- 12 条 C2S handler ----

// RegisterNeidanHandlers 把 12 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterFabaoHandlers 同策略）。
func RegisterNeidanHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := neidanHandler{Cfg: cfg}
	reg := map[string]Handler{}

	// 1533 auto_lianhua [0 参] → 一键炼化：推进英雄内丹等级，回 1526/1525/1518。
	reg["rpc_server_neidan_auto_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if s := ensureHeroNeidan(st); s != nil {
				s.Level++ // 待真机调：一键炼化的提升幅度
			}
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{neidanMaxStep})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{int32(0), int32(1)})
			hh.reply(a, fnClientNeidanAdd, neidanAddValues(heroNeidanOwnerID, neidanSlotsOfOwner(st, heroNeidanOwnerID)))
		}, true
	}}

	// 1534 buy_lianhua [0 参] → 扣 Cash 并回 1519 buy_lianhua_info（3 值）。
	reg["rpc_server_neidan_buy_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if st != nil && st.Cash >= neidanBuyLianhuaCash {
				st.Cash -= neidanBuyLianhuaCash // 待真机调：购买单价
			}
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
		}, true
	}}

	// 1535 can_auto_lianhua [0 参] → 1520 = 1 值（1=可一键炼化）。
	reg["rpc_server_neidan_can_auto_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanCanAutoLianhua, []interface{}{int32(1)})
		}, true
	}}

	// 1536 drag [内丹id, owner_id, idx] → 改 OwnerID/Pos，回 1530 up_info。
	// 目标栏位已有内丹时交换回源栏位，符合客户端拖拽语义。
	reg["rpc_server_neidan_drag"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		ownerID, ok2 := argInt32(args, 1)
		idx, ok3 := argInt32(args, 2)
		if !ok1 || !ok2 || !ok3 || idx < 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			if s == nil {
				// 老档/非法 id 也回一份只读快照，避免面板停在等待应答。
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(id))
				return
			}
			oldOwner, oldPos := s.OwnerID, s.Pos
			if other := neidanSlotAt(st, ownerID, idx); other != nil && other != s {
				other.OwnerID, other.Pos = oldOwner, oldPos
			}
			s.OwnerID, s.Pos = ownerID, idx
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(id))
		}, true
	}}

	// 1537 lianhua [idx] → 加经验并推进阶数，回 1526/1524/1525。
	reg["rpc_server_neidan_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 1 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if s := ensureHeroNeidan(st); s != nil {
				s.Exp += neidanLianhuaExpGain // 待真机调
			}
			step := idx + 1
			if step > neidanMaxStep {
				step = neidanMaxStep
			}
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{step})
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanMaxStep, int32(1)})
		}, true
	}}

	// 1538 lianhua_info [0 参] → 面板初始化：1519 + 1524 + 1525 + 1526 + 1527。
	reg["rpc_server_neidan_lianhua_info"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanMaxStep, int32(1)})
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{int32(1)})
			hh.reply(a, fnClientNeidanPackSize, neidanPackSizeValues(heroNeidanOwnerID, neidanDefaultPackSize))
		}, true
	}}

	// 1539 merge_all [0 参] → 合并同 typeid+level 的内丹，回 1522 del + 1530。
	reg["rpc_server_neidan_merge_all"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			removed := []uint32{}
			if st != nil {
				type mergeKey struct{ typeID, level uint32 }
				survivor := map[mergeKey]uint32{}
				for _, s := range st.NeidanPack {
					key := mergeKey{s.TypeID, s.Level}
					if id, ok := survivor[key]; ok {
						removed = append(removed, s.ID)
						// 按 id 找保留者加经验，避免边删边移动下标（待真机调公式）。
						for j := range st.NeidanPack {
							if st.NeidanPack[j].ID == id {
								st.NeidanPack[j].Exp += s.Exp
								break
							}
						}
					} else {
						survivor[key] = s.ID
					}
				}
				drop := map[uint32]bool{}
				for _, id := range removed {
					drop[id] = true
				}
				kept := st.NeidanPack[:0]
				for _, s := range st.NeidanPack {
					if !drop[s.ID] {
						kept = append(kept, s)
					}
				}
				st.NeidanPack = kept
			}
			hh.reply(a, fnClientNeidanDel, neidanDelValues(heroNeidanOwnerID, removed))
			id := ^uint32(0) // 空包时 int32(id) == -1（owner_id），客户端按无内丹处理
			if s := neidanFirstOfOwner(st, heroNeidanOwnerID); s != nil {
				id = s.ID
			}
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(id))
		}, true
	}}

	// 1540 open_pack [idx] → 保证英雄该栏位有内丹，回 1527 + 1518。
	reg["rpc_server_neidan_open_pack"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanSlotAt(st, heroNeidanOwnerID, idx)
			if s == nil && st != nil {
				st.NeidanPack = append(st.NeidanPack, fs2server.NeidanSlot{
					ID: nextNeidanID(st), TypeID: neidanDefaultTypeID, OwnerID: heroNeidanOwnerID,
					Pos: idx, Level: neidanDefaultLevel, SType: neidanDefaultSType,
				})
				s = &st.NeidanPack[len(st.NeidanPack)-1]
			}
			hh.reply(a, fnClientNeidanPackSize, neidanPackSizeValues(heroNeidanOwnerID, neidanDefaultPackSize))
			slots := []fs2server.NeidanSlot{}
			if s != nil {
				slots = append(slots, *s)
			}
			hh.reply(a, fnClientNeidanAdd, neidanAddValues(heroNeidanOwnerID, slots))
		}, true
	}}

	// 1541 pack_info [owner_id]（-1=英雄，其余=summon_id）→ 回 1530 up_info。
	// 取证：1530 的 2 个上线值是 neidan_id:int32 + struct237 数组。
	reg["rpc_server_neidan_pack_info"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		ownerID, ok := argInt32(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			id := uint32(ownerID) // 空包时 int32(id) 还原为 owner_id
			if s := neidanFirstOfOwner(st, ownerID); s != nil {
				id = s.ID
			}
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(id))
		}, true
	}}

	// 1542 right_click_summ_neidan [内丹id] → 从灵兽取回英雄背包，回 1530。
	reg["rpc_server_neidan_right_click_summ_neidan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok := neidanArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if s := neidanByID(st, id); s != nil {
				// 先算空位再改 OwnerID，否则 s 自己会被当成已占栏位。
				pos := neidanFreePos(st, heroNeidanOwnerID)
				s.OwnerID = heroNeidanOwnerID
				s.Pos = pos
			}
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(id))
		}, true
	}}

	// 1543 right_click_user_neidan [内丹id, summon_id] → 装备到灵兽，回 1528 put_on_summ。
	reg["rpc_server_neidan_right_click_user_neidan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		summonID, ok2 := argInt32(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if s := neidanByID(st, id); s != nil {
				pos := neidanFreePos(st, summonID)
				s.OwnerID = summonID
				s.Pos = pos
			}
			hh.reply(a, fnClientNeidanPutOnSumm, []interface{}{int32(id)})
		}, true
	}}

	// 1544 zhaohuan [flag]（1=元宝，2=召唤符半价）→ 扣费新增 NeidanSlot，回 1523 struct70 标量。
	// 体感修复（#71）：旧实现余额不足时跳过扣费但仍无条件产出新内丹（白嫖）——
	// 改为余额不足拒绝：不扣费、不产出，回 1531 zhaohuan_result=0（失败标记，
	// 客户端面板需要一次应答回到可操作状态）。
	reg["rpc_server_neidan_zhaohuan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		flag, ok := argInt32(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			cost := neidanZhaohuanYB
			if flag == 2 {
				cost /= 2 // 客户端召唤符半价，待真机调
			}
			if st == nil || st.Yuanbao < cost {
				// 1531 arg_count=2 → 1 值：0=失败。
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			st.Yuanbao -= cost
			slot := fs2server.NeidanSlot{
				ID: nextNeidanID(st), TypeID: neidanDefaultTypeID, OwnerID: heroNeidanOwnerID,
				Pos: neidanFreePos(st, heroNeidanOwnerID), Level: neidanDefaultLevel, SType: neidanDefaultSType,
			}
			st.NeidanPack = append(st.NeidanPack, slot)
			// 1523 arg_count=2 → 1 个值，且是 struct70 标量（array:-2）。
			hh.reply(a, fnClientNeidanGetNewNeidan, []interface{}{neidanStructMap(slot)})
			hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(1)})
		}, true
	}}

	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("neidan: rpc.cfg 缺 %s", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}
