package handlers

import (
	"log"
	"sort"

	"fs2server"
	"fs2server/proto"
)

// handlers/fabao.go 是法宝模块 8 条 C2S（fid 1105-1112）的 handler 与 S2C 回包。
//
// wire 口径（不是猜的，逐条对过客户端源码）：
//
//	rpc.cfg 的 ArgList[0] 是 ctx 占位，ArgList[1] 是第一个 arg_type 条目。
//	客户端 `_offline/exported/game/net/handler.lua.dec:195`（C2S 代理）与 :350（S2C 分发）
//	都只遍历 ArgList[2:]，ctx 由 `stub_func(self.context, unpack(args))` 注入。
//	因此 **wire 上的值个数恒为 arg_count-1**，与 proto.PackCall 的
//	`len(values) == len(ArgList)-2` 完全对齐：
//	  - C2S 1105 [jingjie, 1, count]：ctx 槽位(arg_type:3)不上线，UnpackCall 产出 3 个 int32；
//	  - S2C 1098/1102 arg_count=2 → wire 只有 1 个 int32（fabao_id）。brief 里写的
//	    "2×int32 / 第2参数发0" 把 ctx 槽位误算成了上线参数，按客户端事实只发 fabao_id，
//	    否则 PackCall 直接报错、回包根本发不出去。
//
// C2S / S2C 对应表（fid 取自 embed/rpc.cfg:4691-4752，module:cmd/fabao）：
//
//	1105 exchange_material → 1098 fabao_info
//	1106 init              → 1098 + 1099 + 1097
//	1107 init_allpos       → 1098 + 1099 + 1097
//	1108 jilian            → 1097 fabao_fazhen_info
//	1109 jilian_confirm    → 1097 fabao_fazhen_info
//	1110 set_chant         → 1096 fabao_cprop
//	1111 setfight          → 1102 fabao_setfight
//	1112 swap              → 1098 ×2
//
// struct 布局（rpc.cfg:1053-1061）：
//
//	194 i_key_value_pair_t = {iKey:int32, iValue:int32}，1099 的 arg 2 是 array:-1；
//	195 c_key_value_pair_t = {iKey:int32, cValue:string}，1096 的 arg 2 是 array:-1；
//	196 fazhen_info_t      = {iFazhen:int32, KeyValuePair:194数组}，1097 的 arg 2 是标量(-2)。
//
// 属性 key 取客户端 data/fabao_prop_rule.lua.dec 的 map_id2name 下标（1-based）：
// 1=iAttack，46=iJingjie，50=cFazhou（法阵名），51=iPos。祭炼数值为占位默认值，
// 待真机调数值；兑换单价同理。

const (
	fnClientFabaoCProp      = "rpc_client_fabao_cprop"
	fnClientFabaoFazhenInfo = "rpc_client_fabao_fazhen_info"
	fnClientFabaoInfo       = "rpc_client_fabao_info"
	fnClientFabaoIProp      = "rpc_client_fabao_iprop"
	fnClientFabaoSetFight   = "rpc_client_fabao_setfight"

	propKeyAttack     int32 = 1
	propKeyAgile      int32 = 7
	propKeyFazhouName int32 = 50

	// 兑换 1 组祭炼材料扣的 Cash = 单价 × 境界。待真机调数值。
	fabaoExchangeCashPerGroup uint64 = 1000
	// 兑换所得材料的记账 key。客户端面板按 QC{jingjie}201 读装备材料，
	// 服务端 Items 目前按字符串 key 记账，这里先用一个自解释键，待真机核对物品 id。
	fabaoMaterialItemKey = "fabao_jilian_material"
	// 每次祭炼消耗的材料组数。基线 stub_login.py 无祭炼模块（0 命中），
	// 消耗口径为发明最小闭环（#72 材料链路修复：旧实现 1105 只产出材料、
	// 1108 祭炼不读不扣——材料链路断+祭炼零成本白嫖）；待真机调数值。
	fabaoJilianCostPerCast uint32 = 1
)

// fabaoMutate 在 actor goroutine 内执行：读 st、改 st、经 hh 发 S2C。
// 状态写入一律走 actor In，handler 只投递，不跨 goroutine 直改 State。
type fabaoMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler)

type fabaoApplyMsg struct {
	h  fabaoHandler
	fn fabaoMutate
}

func (m fabaoApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// fabaoHandler 是 8 条 handler 共用的投递/回包出口。
type fabaoHandler struct{ Cfg *proto.RpcConfig }

func (h fabaoHandler) enqueue(a *fs2server.PlayerActor, fn fabaoMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	select {
	case a.In <- fabaoApplyMsg{h: h, fn: fn}:
	default:
		// In 满时丢弃本次操作（与其他养成 handler 一致，不阻塞网络线程）。
	}
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h fabaoHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("fabao: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("fabao: pack %s err=%v", name, err)
	}
}

// ---- 参数解析（UnpackCall 产出，类型断言防御） ----

func fabaoArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

func fabaoArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

func fabaoAsInt32(v interface{}) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case uint32:
		return int32(n), true
	}
	return 0, false
}

// fabaoLockSet 把 lock_list（array:-1 → []interface{} 或 []int32）转成集合。
func fabaoLockSet(args []interface{}, i int) map[int32]bool {
	out := map[int32]bool{}
	if i < 0 || i >= len(args) {
		return out
	}
	switch v := args[i].(type) {
	case []int32:
		for _, k := range v {
			out[k] = true
		}
	case []interface{}:
		for _, item := range v {
			if k, ok := fabaoAsInt32(item); ok {
				out[k] = true
			}
		}
	}
	return out
}

// ---- state 读写辅助（只在 actor goroutine 内调用） ----

func fabaoByID(st *fs2server.PlayerState, id uint32) *fs2server.FabaoInstance {
	if st == nil || id == 0 {
		return nil
	}
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == id {
			return &st.FabaoList[i]
		}
	}
	return nil
}

func fabaoIndexOf(st *fs2server.PlayerState, id uint32) int {
	if st == nil || id == 0 {
		return -1
	}
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == id {
			return i
		}
	}
	return -1
}

func primaryFabaoID(st *fs2server.PlayerState) uint32 {
	if st == nil || len(st.FabaoList) == 0 {
		return 0
	}
	if st.FightFabaoID != 0 && fabaoByID(st, st.FightFabaoID) != nil {
		return st.FightFabaoID
	}
	return st.FabaoList[0].FabaoID
}

// ensureFazhenSlot 读或建法阵槽（写路径）。
func ensureFazhenSlot(f *fs2server.FabaoInstance, idx int32) *fs2server.FazhenSlot {
	for i := range f.Fazhen {
		if f.Fazhen[i].Index == idx {
			if f.Fazhen[i].Props == nil {
				f.Fazhen[i].Props = map[int32]int32{}
			}
			return &f.Fazhen[i]
		}
	}
	f.Fazhen = append(f.Fazhen, fs2server.NewFazhenSlot(idx))
	return &f.Fazhen[len(f.Fazhen)-1]
}

// fazhenSlot 只读查法阵槽（#72 祭炼拒绝路径用：材料不足时不建空槽）。
func fazhenSlot(f *fs2server.FabaoInstance, idx int32) *fs2server.FazhenSlot {
	for i := range f.Fazhen {
		if f.Fazhen[i].Index == idx {
			return &f.Fazhen[i]
		}
	}
	return nil
}

// ---- S2C 组包 ----

// fabaoInfoValues / fabaoSetfightValues 只有 1 个上线参数：见文件头 ctx 口径。
func fabaoInfoValues(id uint32) []interface{}     { return []interface{}{int32(id)} }
func fabaoSetfightValues(id uint32) []interface{} { return []interface{}{int32(id)} }

// packStruct 的 toSlice 只认 []interface{}，不认 []map[string]interface{}，
// 所以数组元素统一装进 []interface{}（元素本身仍是 map）。
func sortedIPropPairs(props map[int32]int32) []interface{} {
	pairs := make([]interface{}, 0, len(props))
	for k, v := range props {
		pairs = append(pairs, map[string]interface{}{"iKey": k, "iValue": v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		ki := pairs[i].(map[string]interface{})["iKey"].(int32)
		kj := pairs[j].(map[string]interface{})["iKey"].(int32)
		return ki < kj
	})
	return pairs
}

func fabaoIPropValues(f *fs2server.FabaoInstance) []interface{} {
	return []interface{}{int32(f.FabaoID), sortedIPropPairs(f.Props)}
}

func fabaoCPropValues(id uint32, key int32, value string) []interface{} {
	return []interface{}{
		int32(id),
		[]interface{}{map[string]interface{}{"iKey": key, "cValue": value}},
	}
}

func fabaoFazhenValues(id uint32, slot *fs2server.FazhenSlot) []interface{} {
	return []interface{}{
		int32(id),
		map[string]interface{}{
			"iFazhen":      slot.Index,
			"KeyValuePair": sortedIPropPairs(slot.Props),
		},
	}
}

// sendInit 对每只法宝发 info + iprop，再对每个法阵槽发 fazhen_info。
// 老档没有法阵槽时补发一个 iFazhen=1 的空槽（只用于回包，不改 state），
// 保证 init 的三种回包都上线。
func (h fabaoHandler) sendInit(a *fs2server.PlayerActor, st *fs2server.PlayerState) {
	if st == nil || len(st.FabaoList) == 0 {
		return
	}
	for i := range st.FabaoList {
		f := &st.FabaoList[i]
		h.reply(a, fnClientFabaoInfo, fabaoInfoValues(f.FabaoID))
		h.reply(a, fnClientFabaoIProp, fabaoIPropValues(f))
		slots := f.Fazhen
		if len(slots) == 0 {
			slots = []fs2server.FazhenSlot{{Index: 1, Props: map[int32]int32{}}}
		}
		for j := range slots {
			h.reply(a, fnClientFabaoFazhenInfo, fabaoFazhenValues(f.FabaoID, &slots[j]))
		}
	}
}

// ---- 8 条 C2S handler ----

// FabaoExchangeMaterial 处理 rpc_server_fabao_exchange_material(1105)。
// args = [jingjie, 1, count]；第 2 参是客户端面板写死的兑换类型，服务端不解释。
type FabaoExchangeMaterial struct{ fabaoHandler }

func (h FabaoExchangeMaterial) Handle(a *fs2server.PlayerActor, args []interface{}) {
	jingjie, ok1 := argInt32(args, 0)
	_, ok2 := argInt32(args, 1)
	count, ok3 := argInt32(args, 2)
	if !ok1 || !ok2 || !ok3 || jingjie <= 0 || count <= 0 {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		cost := uint64(count) * uint64(jingjie) * fabaoExchangeCashPerGroup
		if st.Cash >= cost {
			st.Cash -= cost
			if st.Items == nil {
				st.Items = map[string]uint32{}
			}
			st.Items[fabaoMaterialItemKey] += uint32(count)
		}
		// 余额不足也回一次 info：客户端面板需要一次应答才能回到可操作状态。
		hh.reply(a, fnClientFabaoInfo, fabaoInfoValues(primaryFabaoID(st)))
	})
}

// FabaoInit 处理 rpc_server_fabao_init(1106)，0 个有效参数（ctx 不上线）。
type FabaoInit struct{ fabaoHandler }

func (h FabaoInit) Handle(a *fs2server.PlayerActor, args []interface{}) {
	_ = args
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		hh.sendInit(a, st)
	})
}

// FabaoInitAllPos 处理 rpc_server_fabao_init_allpos(1107)，0 个有效参数。
// 客户端 net/fabao.lua.dec:103 在首次收到 iprop 且 iPos==0 时反向触发。
type FabaoInitAllPos struct{ fabaoHandler }

func (h FabaoInitAllPos) Handle(a *fs2server.PlayerActor, args []interface{}) {
	_ = args
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		hh.sendInit(a, st)
	})
}

// FabaoJilian 处理 rpc_server_fabao_jilian(1108)。
// args = [fabao_id, fazhen_idx, jilian_level, lock_list]。
type FabaoJilian struct{ fabaoHandler }

func (h FabaoJilian) Handle(a *fs2server.PlayerActor, args []interface{}) {
	id, okID := fabaoArgID(args, 0)
	idx, okIdx := argInt32(args, 1)
	level, okLevel := argInt32(args, 2)
	if !okID || !okIdx || !okLevel || idx <= 0 || level <= 0 {
		return
	}
	locks := fabaoLockSet(args, 3)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		// 材料消耗（#72 材料链路闭环）：1105 兑换的材料是祭炼的唯一消耗源，
		// 余额不足拒绝且不写属性（对齐 #71 内丹余额拒绝模式），回当前
		// fazhen 快照让面板恢复可操作。
		if st.Items[fabaoMaterialItemKey] < fabaoJilianCostPerCast {
			if slot := fazhenSlot(f, idx); slot != nil {
				hh.reply(a, fnClientFabaoFazhenInfo, fabaoFazhenValues(id, slot))
			} else {
				hh.reply(a, fnClientFabaoInfo, fabaoInfoValues(primaryFabaoID(st)))
			}
			return
		}
		st.Items[fabaoMaterialItemKey] -= fabaoJilianCostPerCast
		slot := ensureFazhenSlot(f, idx)
		// 祭炼属性占位数值，待真机调数值；lock_list 中的 key 保留旧值。
		for _, kv := range []struct{ key, value int32 }{
			{propKeyAttack, 10 + level},
			{propKeyAgile, 5 + level},
		} {
			if locks[kv.key] {
				continue
			}
			slot.Props[kv.key] = kv.value
		}
		hh.reply(a, fnClientFabaoFazhenInfo, fabaoFazhenValues(id, slot))
	})
}

// FabaoJilianConfirm 处理 rpc_server_fabao_jilian_confirm(1109)。
// 祭炼结果已在 1108 落入 Fazhen.Props；确认阶段保证槽位存在并回当前快照。
type FabaoJilianConfirm struct{ fabaoHandler }

func (h FabaoJilianConfirm) Handle(a *fs2server.PlayerActor, args []interface{}) {
	id, okID := fabaoArgID(args, 0)
	idx, okIdx := argInt32(args, 1)
	if !okID || !okIdx || idx <= 0 {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		slot := ensureFazhenSlot(f, idx)
		hh.reply(a, fnClientFabaoFazhenInfo, fabaoFazhenValues(id, slot))
	})
}

// FabaoSetChant 处理 rpc_server_fabao_set_chant(1110)，args = [fabao_id, new_name]。
type FabaoSetChant struct{ fabaoHandler }

func (h FabaoSetChant) Handle(a *fs2server.PlayerActor, args []interface{}) {
	id, okID := fabaoArgID(args, 0)
	name, okName := fabaoArgString(args, 1)
	if !okID || !okName {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		f.Name = name
		// cFazhou 的 map_id2name 下标是 50，客户端 cprop handler 会写回法阵名。
		hh.reply(a, fnClientFabaoCProp, fabaoCPropValues(id, propKeyFazhouName, name))
	})
}

// FabaoSetFight 处理 rpc_server_fabao_setfight(1111)，args = [fabao_id]；0 = 取消出战。
type FabaoSetFight struct{ fabaoHandler }

func (h FabaoSetFight) Handle(a *fs2server.PlayerActor, args []interface{}) {
	id, ok := fabaoArgID(args, 0)
	if !ok {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		if id != 0 && fabaoByID(st, id) == nil {
			return
		}
		st.FightFabaoID = id
		hh.reply(a, fnClientFabaoSetFight, fabaoSetfightValues(id))
	})
}

// FabaoSwap 处理 rpc_server_fabao_swap(1112)，args = [id1, id2]（实例 id）。
type FabaoSwap struct{ fabaoHandler }

func (h FabaoSwap) Handle(a *fs2server.PlayerActor, args []interface{}) {
	id1, ok1 := fabaoArgID(args, 0)
	id2, ok2 := fabaoArgID(args, 1)
	if !ok1 || !ok2 || id1 == 0 || id2 == 0 {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		i, j := fabaoIndexOf(st, id1), fabaoIndexOf(st, id2)
		if i < 0 || j < 0 {
			return
		}
		st.FabaoList[i].Pos, st.FabaoList[j].Pos = st.FabaoList[j].Pos, st.FabaoList[i].Pos
		hh.reply(a, fnClientFabaoInfo, fabaoInfoValues(id1))
		hh.reply(a, fnClientFabaoInfo, fabaoInfoValues(id2))
	})
}

// RegisterFabaoHandlers 把 8 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterTeamHandlers 同策略）。
func RegisterFabaoHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := fabaoHandler{Cfg: cfg}
	handlers := map[string]Handler{
		"rpc_server_fabao_exchange_material": FabaoExchangeMaterial{base},
		"rpc_server_fabao_init":              FabaoInit{base},
		"rpc_server_fabao_init_allpos":       FabaoInitAllPos{base},
		"rpc_server_fabao_jilian":            FabaoJilian{base},
		"rpc_server_fabao_jilian_confirm":    FabaoJilianConfirm{base},
		"rpc_server_fabao_set_chant":         FabaoSetChant{base},
		"rpc_server_fabao_setfight":          FabaoSetFight{base},
		"rpc_server_fabao_swap":              FabaoSwap{base},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
