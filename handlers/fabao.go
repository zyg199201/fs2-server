package handlers

import (
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
	zhenfacfg "fs2server/internal/zhenfa"
	"log"
	"math/rand"
	"sort"

	"fs2server"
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
// 1=iAttack；iJingjie/iFightPoint/cFazhou/iPos 由 fs2server.FabaoPropNameToID
// 反查（实测 42/45/46/47），不写死下标。

const (
	fnClientFabaoCProp      = "rpc_client_fabao_cprop"
	fnClientFabaoFazhenInfo = "rpc_client_fabao_fazhen_info"
	fnClientFabaoInfo       = "rpc_client_fabao_info"
	fnClientFabaoIProp      = "rpc_client_fabao_iprop"
	fnClientFabaoSetFight   = "rpc_client_fabao_setfight"

	propKeyAttack int32 = 1
	propKeyAgile  int32 = 7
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
	// 走 Send：actor 关闭（玩家下线）时返回 false 而不是向已关闭 channel 发送 panic。
	a.Send(fabaoApplyMsg{h: h, fn: fn})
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

// 1098/1102 只有 1 个上线参数：见文件头 ctx 口径。
// 1098/1099/1096/1097 的完整组包在 fs2server 根包（fabao_props.go），
// 登录推送与 handlers 共用。
func fabaoSetfightValues(id uint32) []interface{} { return []interface{}{int32(id)} }

// sendInit 对每只法宝发 info + iprop，再对每个法阵槽发 fazhen_info。
// 老档没有法阵槽时补发一个 iFazhen=1 的空槽（只用于回包，不改 state），
// 保证 init 的三种回包都上线。
func (h fabaoHandler) sendInit(a *fs2server.PlayerActor, st *fs2server.PlayerState) {
	if st == nil || len(st.FabaoList) == 0 {
		return
	}
	for i := range st.FabaoList {
		f := &st.FabaoList[i]
		h.reply(a, fnClientFabaoInfo, fs2server.BuildFabaoInfoValues(f.FabaoID))
		h.reply(a, fnClientFabaoIProp, fs2server.BuildFabaoIPropValues(f))
		slots := f.Fazhen
		if len(slots) == 0 {
			slots = []fs2server.FazhenSlot{{Index: 1, Props: map[int32]int32{}}}
		}
		for j := range slots {
			h.reply(a, fnClientFabaoFazhenInfo, fs2server.BuildFabaoFazhenValues(f.FabaoID, &slots[j]))
		}
	}
}

// ---- 8 条 C2S handler ----

type FabaoExchangeMaterial struct{ fabaoHandler }

// FabaoExchangeMaterial 处理 rpc_server_fabao_exchange_material(1105)。
// 2026-12-08 用户口径：兑换界面已删除，1105 同步停用（静默忽略，兼容旧客户端重复调用）。
// 祭炼材料改由沙界副本与承塔杀妖掉落（见 zhenfacfg.FazhenActivityLoot）。
func (h FabaoExchangeMaterial) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_fabao_exchange_material", args, 0, 0) {
		return
	}
}

// FabaoInit 处理 rpc_server_fabao_init(1106)，0 个有效参数（ctx 不上线）。
type FabaoInit struct{ fabaoHandler }

func (h FabaoInit) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_fabao_init", args, 0, 0) {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		hh.sendInit(a, st)
	})
}

// FabaoInitAllPos 处理 rpc_server_fabao_init_allpos(1107)，0 个有效参数。
// 客户端 net/fabao.lua.dec:103 在首次收到 iprop 且 iPos==0 时反向触发。
type FabaoInitAllPos struct{ fabaoHandler }

func (h FabaoInitAllPos) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_fabao_init_allpos", args, 0, 0) {
		return
	}
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		hh.sendInit(a, st)
	})
}

// FabaoJilian 处理 rpc_server_fabao_jilian(1108)。
// args = [fabao_id, fazhen_idx, jilian_level, lock_list]。
type FabaoJilian struct{ fabaoHandler }

func (h FabaoJilian) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	const op = "rpc_server_fabao_jilian"
	if !guardArgCount(a, op, args, 4, 4) {
		return
	}
	id32, okID := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	idx, okIdx := guardInt32(a, op, args, 1, 1, validate.MaxInt32)
	level, okLevel := guardInt32(a, op, args, 2, 1, 3)
	if !okID || !okIdx || !okLevel {
		return
	}
	lockList, okLocks := guardInt32ListAllowEmpty(a, op, args, 3, 5)
	if !okLocks {
		return
	}
	locks := make(map[int32]bool, len(lockList))
	for _, pos := range lockList {
		if pos < 0 || pos > 4 {
			reject(a, op, "lock position out of range")
			return
		}
		locks[pos] = true
	}
	id := uint32(id32)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		// 家园前置：必须先建成法宝祭炼阵（B061-B064）才能祭炼。
		if !st.HomeHasBuiltFabaoJilian() {
			SendSystemTip(a, hh.Cfg, "请先建造法宝祭炼阵")
			replyFabaoFazhenCurrent(a, hh, st, f, id, idx)
			return
		}
		cfg, ok := zhenfacfg.FazhenConfigAt(idx)
		if !ok {
			replyFabaoFazhenCurrent(a, hh, st, f, id, idx)
			return
		}
		// 消耗取自 fazhen_config（1 基下标与客户端数组一致）：
		// 1/2/3 级分别用 stuff1/2/3 与 cost；3 级锁定改用 stuff3_1/3_2 与 lock_cash。
		stuff, cash := cfg.Stuff1, cfg.Cost
		switch level {
		case 2:
			stuff = cfg.Stuff2
		case 3:
			switch len(locks) {
			case 1:
				stuff, cash = cfg.Stuff3_1, cfg.LockCash1
			case 2:
				stuff, cash = cfg.Stuff3_2, cfg.LockCash2
			default:
				stuff = cfg.Stuff3
			}
		}
		fs2server.EnsureItems(st)
		// 任一材料/金钱不足：不写属性、不扣资源，回当前快照让面板恢复可操作。
		for _, it := range stuff {
			if it.Count > 0 && st.Items[it.Item] < it.Count {
				replyFabaoFazhenCurrent(a, hh, st, f, id, idx)
				return
			}
		}
		if cash > 0 && st.Cash < uint64(cash) {
			replyFabaoFazhenCurrent(a, hh, st, f, id, idx)
			return
		}

		// 走 ConsumeItem 同步客户端 item_mgr（366/367），否则祭炼后材料数量不刷新。
		types := make([]string, 0, len(stuff))
		for _, it := range stuff {
			if it.Count == 0 {
				continue
			}
			if err := ConsumeItem(a, hh.Cfg, it.Item, it.Count); err != nil {
				log.Printf("fabao: uid=%d 祭炼扣 %s 失败: %v", st.UID, it.Item, err)
				replyFabaoFazhenCurrent(a, hh, st, f, id, idx)
				return
			}
			types = append(types, it.Item)
		}
		if cash > 0 {
			fs2server.DeductCash(st, uint64(cash))
		}

		slot := ensureFazhenSlot(f, idx)
		rollFazhenProps(slot, zhenfacfg.FazhenPropRange(cfg.Jingjie), int(level), locks)
		// 活动面板「法宝升级」每次成功祭炼计 1 次（act_acount=1，做满发赏金）。
		fs2server.ActivityProgress(st, fs2server.ActivityFabaoJilian, 1)
		hh.reply(a, fnClientFabaoFazhenInfo, fs2server.BuildFabaoFazhenValues(id, slot))
		if len(types) > 0 {
			sendMaterialCount(a, hh.Cfg, st, types)
		}
	})
}

// replyFabaoFazhenCurrent 回当前法阵快照；槽不存在时回 1098 让面板恢复。
func replyFabaoFazhenCurrent(a *fs2server.PlayerActor, hh fabaoHandler, st *fs2server.PlayerState,
	f *fs2server.FabaoInstance, id uint32, idx int32) {
	if slot := fazhenSlot(f, idx); slot != nil {
		hh.reply(a, fnClientFabaoFazhenInfo, fs2server.BuildFabaoFazhenValues(id, slot))
		return
	}
	hh.reply(a, fnClientFabaoInfo, fs2server.BuildFabaoInfoValues(primaryFabaoID(st)))
}

// rollFazhenProps 重新生成法阵属性：锁定位置保留旧值，其余随机抽
// level..level+2 项（最多填满 5 个位置），值取 fazhen_prop_range 基准。
//
// lock_list 的语义是**属性位置**（0 基，对应客户端 5 个属性格的 KeyValuePair 下标），
// 不是属性 key：客户端 fabao_jilian_panel.lua.dec:183-187 先 lock_index-1 再上线。
func rollFazhenProps(slot *fs2server.FazhenSlot, ranges map[string]int32, level int, lockPos map[int32]bool) {
	if slot == nil || len(ranges) == 0 {
		return
	}
	// 当前属性按 key 升序排列（与 1097 下发顺序一致），锁定位置按此顺序取 key。
	ordered := make([]int32, 0, len(slot.Props))
	for k := range slot.Props {
		ordered = append(ordered, k)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })

	keep := make(map[int32]int32, len(lockPos))
	for pos := range lockPos {
		if pos >= 0 && int(pos) < len(ordered) {
			key := ordered[pos]
			keep[key] = slot.Props[key]
		}
	}

	keys := make([]int32, 0, len(ranges))
	values := make(map[int32]int32, len(ranges))
	for name, v := range ranges {
		key := fs2server.FabaoPropNameToID(name)
		if key <= 0 {
			continue
		}
		if _, locked := keep[key]; locked {
			continue
		}
		keys = append(keys, key)
		values[key] = v
	}
	if len(keys) == 0 {
		return
	}
	rand.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })

	n := level + rand.Intn(3) // level .. level+2
	if maxNew := 5 - len(keep); n > maxNew {
		n = maxNew
	}
	if n > len(keys) {
		n = len(keys)
	}
	if n < 0 {
		n = 0
	}
	out := make(map[int32]int32, len(keep)+n)
	for k, v := range keep {
		out[k] = v
	}
	for _, key := range keys[:n] {
		out[key] = values[key]
	}
	slot.Props = out
}

// FabaoJilianConfirm 处理 rpc_server_fabao_jilian_confirm(1109)。
// 祭炼结果已在 1108 落入 Fazhen.Props；确认阶段保证槽位存在并回当前快照。
type FabaoJilianConfirm struct{ fabaoHandler }

func (h FabaoJilianConfirm) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	const op = "rpc_server_fabao_jilian_confirm"
	if !guardArgCount(a, op, args, 2, 2) {
		return
	}
	id32, okID := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	idx, okIdx := guardInt32(a, op, args, 1, 1, validate.MaxInt32)
	if !okID || !okIdx {
		return
	}
	id := uint32(id32)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		slot := ensureFazhenSlot(f, idx)
		hh.reply(a, fnClientFabaoFazhenInfo, fs2server.BuildFabaoFazhenValues(id, slot))
	})
}

// FabaoSetChant 处理 rpc_server_fabao_set_chant(1110)，args = [fabao_id, new_name]。
type FabaoSetChant struct{ fabaoHandler }

func (h FabaoSetChant) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	const op = "rpc_server_fabao_set_chant"
	if !guardArgCount(a, op, args, 2, 2) {
		return
	}
	id32, okID := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	name, okName := guardString(a, op, args, 1, 64, true)
	if !okID || !okName {
		return
	}
	id := uint32(id32)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		f := fabaoByID(st, id)
		if f == nil {
			return
		}
		f.Name = name
		// cFazhou 的 map_id2name 下标由 fabao_prop_rule 反查（实测 46），
		// 客户端 cprop handler 会写回法阵名。
		if key := fs2server.FabaoPropNameToID("cFazhou"); key > 0 {
			hh.reply(a, fnClientFabaoCProp, fs2server.BuildFabaoCPropValues(id, key, name))
		}
	})
}

// FabaoSetFight 处理 rpc_server_fabao_setfight(1111)，args = [fabao_id]；0 = 取消出战。
type FabaoSetFight struct{ fabaoHandler }

func (h FabaoSetFight) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	const op = "rpc_server_fabao_setfight"
	if !guardArgCount(a, op, args, 1, 1) {
		return
	}
	id32, ok := guardInt32(a, op, args, 0, 0, validate.MaxInt32)
	if !ok {
		return
	}
	id := uint32(id32)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		if id != 0 && fabaoByID(st, id) == nil {
			return
		}
		fs2server.SetFightFabaoID(st, id)
		hh.reply(a, fnClientFabaoSetFight, fabaoSetfightValues(id))
	})
}

// FabaoSwap 处理 rpc_server_fabao_swap(1112)，args = [id1, id2]（实例 id）。
type FabaoSwap struct{ fabaoHandler }

func (h FabaoSwap) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	const op = "rpc_server_fabao_swap"
	if !guardArgCount(a, op, args, 2, 2) {
		return
	}
	id1_32, ok1 := guardInt32(a, op, args, 0, 1, validate.MaxInt32)
	id2_32, ok2 := guardInt32(a, op, args, 1, 1, validate.MaxInt32)
	if !ok1 || !ok2 {
		return
	}
	id1, id2 := uint32(id1_32), uint32(id2_32)
	h.enqueue(a, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh fabaoHandler) {
		i, j := fabaoIndexOf(st, id1), fabaoIndexOf(st, id2)
		if i < 0 || j < 0 {
			return
		}
		st.FabaoList[i].Pos, st.FabaoList[j].Pos = st.FabaoList[j].Pos, st.FabaoList[i].Pos
		hh.reply(a, fnClientFabaoInfo, fs2server.BuildFabaoInfoValues(id1))
		hh.reply(a, fnClientFabaoInfo, fs2server.BuildFabaoInfoValues(id2))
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
