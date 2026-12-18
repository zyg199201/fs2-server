package handlers

// handlers/xinfa.go —— 心法系统（module/xinfa）9 条 C2S 的 handler 与 8 条 S2C 回包。
//
// wire 口径与 T3 法宝 / T4 召唤 / 内丹一致：rpc.cfg 的 ArgList[0] 是 ctx 占位、
// ArgList[1] 是返回值槽，客户端 C2S 代理与 S2C 分发都只遍历 ArgList[2:]，
// 所以 proto.PackCall 要求 len(values) == arg_count-1。
//
// C2S（embed/rpc.cfg:5990-6010）：
//   1454 xinfa_book_remain_cnt     无参      → 回 1447
//   1455 xinfa_exchange_shengwang  [金额]    → 回 1453
//   1456 xinfa_learn_skill         [心法id]  → 回 1448
//   1457 xinfa_reset_skill         无参      → 回 1453
//   1458 xinfa_set_auto_use        [0/1]     → 回 1452
//   1459 xinfa_show_panel          无参      → 回 1450
//   1460 xinfa_show_shengwang_panel 无参     → 回 1451
//   1461 xinfa_try_wing            无参      → 回 1446
//   1462 xinfa_use_cunfang         无参      → 回 1453
//
// S2C（arg_count-1 个值）：
//   1446 xinfa_active               0 值
//   1447 xinfa_book_remain_cnt      1 值 [剩余次数]
//   1448 xinfa_learn_skill         5 值 [心法id, 等级, 效果[], 下级需求, 下级效果[]]
//   1449 xinfa_shengwang_full       0 值
//   1450 xinfa_show_panel           8 值 [熟练, 声望, 声望上限, 境界上限, 羽化,
//                                         心法列表[], 剩余秘录, 清心丹需求]
//   1451 xinfa_show_shengwang_panel 1 值 [声望]
//   1452 xinfa_update_auto_use      1 值 [0/1]
//   1453 xinfa_update_xinfa         4 值 [熟练, 声望, 剩余秘录, 清心丹需求]
//
// struct233 xinfa_info_t（rpc.cfg:5975 的 class_index:233 → StructIndex 234）
//   = {Id, iLevel, iNeedXinfa, iEffectValue[], iNextEffectValue[]}，
//   其中两个数组是 int32 长度前缀数组（array:-1）。
//
// 并发：所有 State 读写都在 actor goroutine 内执行（通过 a.In 投递），
// 与 neidan/fabao 同一范式；handler 线程只做参数解析。

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

const (
	fnClientXinfaActive                = "rpc_client_xinfa_active"
	fnClientXinfaBookRemainCnt         = "rpc_client_xinfa_book_remain_cnt"
	fnClientXinfaLearnSkill            = "rpc_client_xinfa_learn_skill"
	fnClientXinfaShengWangFull         = "rpc_client_xinfa_shengwang_full"
	fnClientXinfaShowPanel             = "rpc_client_xinfa_show_panel"
	fnClientXinfaShowShengWang         = "rpc_client_xinfa_show_shengwang_panel"
	fnClientXinfaUpdateAutoUse         = "rpc_client_xinfa_update_auto_use"
	fnClientXinfaUpdateXinfa           = "rpc_client_xinfa_update_xinfa"
	fnServerXinfaBookRemainCnt         = "rpc_server_xinfa_book_remain_cnt"
	fnServerXinfaExchangeShengW        = "rpc_server_xinfa_exchange_shengwang"
	fnServerXinfaLearnSkill            = "rpc_server_xinfa_learn_skill"
	fnServerXinfaResetSkill            = "rpc_server_xinfa_reset_skill"
	fnServerXinfaSetAutoUse            = "rpc_server_xinfa_set_auto_use"
	fnServerXinfaShowPanel             = "rpc_server_xinfa_show_panel"
	fnServerXinfaShowShengWang         = "rpc_server_xinfa_show_shengwang_panel"
	fnServerXinfaTryWing               = "rpc_server_xinfa_try_wing"
	fnServerXinfaUseCunfang            = "rpc_server_xinfa_use_cunfang"
	xinfaExpCeiling             uint32 = 1 << 30 // 熟练度上限，防脏档溢出
)

// xinfaMutate 在 actor goroutine 内执行：读 st、改 st、经 h 发 S2C。
type xinfaMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, h xinfaHandler)

type xinfaApplyMsg struct {
	h  xinfaHandler
	fn xinfaMutate
}

func (m xinfaApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// xinfaHandler 是 9 条 handler 共用的投递/回包出口。
type xinfaHandler struct{ Cfg *proto.RpcConfig }

func (h xinfaHandler) enqueue(a *fs2server.PlayerActor, fn xinfaMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	// 走 Send：actor 关闭（玩家下线）时返回 false 而不是向已关闭 channel 发送 panic。
	a.Send(xinfaApplyMsg{h: h, fn: fn})
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h xinfaHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("xinfa: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("xinfa: pack %s err=%v", name, err)
	}
}

// xinfaC2S 把「解析 + 状态变更」合成 Handler：parse 在 handler 线程解析
// wire 参数并返回纯 mutate 闭包，真正读写 State 的闭包只在 actor In 里跑。
type xinfaC2S struct {
	xinfaHandler
	op      string
	minArgs int
	maxArgs int
	parse   func(args []interface{}) (xinfaMutate, bool)
}

func (h xinfaC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if !guardArgCount(a, h.op, args, h.minArgs, h.maxArgs) {
		return
	}
	if h.parse == nil {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
		reject(a, h.op, "invalid argument type or range")
		return
	}
	h.enqueue(a, fn)
}

// ---- 参数解析 ----

func xinfaArgUint32(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

// ---- S2C 组包 ----

// xinfaInfoList 生成 20 条 struct233 数组。
func xinfaInfoList(st *fs2server.PlayerState) []interface{} {
	capLevel := st.XinfaLevelCap()
	defs := fs2server.XinfaDefs
	out := make([]interface{}, 0, len(defs))
	for i := range defs {
		def := defs[i]
		lv := st.XinfaLevel(def.ID)
		m := map[string]interface{}{
			"Id":               int32(def.ID),
			"iLevel":           int32(lv),
			"iNeedXinfa":       xinfaNeedFor(lv, capLevel),
			"iEffectValue":     fs2server.XinfaEffectValues(def, int32(lv)),
			"iNextEffectValue": fs2server.XinfaEffectValues(def, int32(lv)+1),
		}
		out = append(out, m)
	}
	return out
}

func xinfaNeedFor(level uint32, capLevel int32) int32 {
	if int32(level) >= capLevel {
		return 0
	}
	return int32(fs2server.XinfaNeedExp(int32(level)))
}

// xinfaWingFlag 羽化标记：1 = 已羽化。
func xinfaWingFlag(wing bool) int32 {
	if wing {
		return 1
	}
	return 0
}

// ---- 各回包 ----

// 1450 show_panel = 熟练 + 声望 + 声望上限 + 境界上限 + 羽化 + 心法列表 + 剩余秘录 + 清心丹需求
func (h xinfaHandler) sendShowPanel(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	h.reply(a, fnClientXinfaShowPanel, []interface{}{
		int32(st.Xinfa.Exp),
		int32(st.Xinfa.ShengWang),
		int32(fs2server.XinfaMaxShengWang),
		st.XinfaLevelCap(),
		xinfaWingFlag(st.Xinfa.Wing),
		xinfaInfoList(st),
		st.XinfaBookRemain(),
		st.XinfaQingxinNeedValue(),
	})
}

// 1453 update_xinfa = 熟练 + 声望 + 剩余秘录 + 清心丹需求
func (h xinfaHandler) sendUpdateXinfa(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	h.reply(a, fnClientXinfaUpdateXinfa, []interface{}{
		int32(st.Xinfa.Exp),
		int32(st.Xinfa.ShengWang),
		st.XinfaBookRemain(),
		st.XinfaQingxinNeedValue(),
	})
}

// 1448 learn_skill = 心法id + 等级 + 效果[] + 下级需求 + 下级效果[]
func (h xinfaHandler) sendLearnSkill(a *fs2server.PlayerActor, def fs2server.XinfaDef, level uint32, capLevel int32) {
	lv := int32(level)
	h.reply(a, fnClientXinfaLearnSkill, []interface{}{
		int32(def.ID),
		lv,
		fs2server.XinfaEffectValues(def, lv),
		xinfaNeedFor(level, capLevel),
		fs2server.XinfaEffectValues(def, lv+1),
	})
}

// ---- C2S handlers ----

// 1459 show_panel：面板全量。
func xinfaShowPanelHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			hh.sendShowPanel(st, a)
		}, true
	}}
}

// 1454 book_remain_cnt：查询今日剩余秘录次数。
func xinfaBookRemainHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			hh.reply(a, fnClientXinfaBookRemainCnt, []interface{}{st.XinfaBookRemain()})
			// 剩余次数为 0 时客户端会提示"今日已达上限"，同族的 1449 是
			// 声望满提示，语义不同，这里不发。
		}, true
	}}
}

// 1456 learn_skill：消耗熟练度升 1 级。
func xinfaLearnHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		id, ok := xinfaArgUint32(args, 0)
		if !ok || id == 0 {
			return nil, false
		}
		if _, ok := fs2server.XinfaDefByID(id); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			def, ok := fs2server.XinfaDefByID(id)
			if !ok {
				log.Printf("xinfa: learn 未知心法 id=%d uid=%d", id, st.UID)
				return
			}
			st.Normalize()
			lv := st.XinfaLevel(id)
			capLevel := st.XinfaLevelCap()
			if int32(lv) >= capLevel {
				SendSystemTip(a, hh.Cfg, "心法等级已达当前境界上限，提升境界后再来。")
				return
			}
			need := fs2server.XinfaNeedExp(int32(lv))
			if need == 0 || st.Xinfa.Exp < need {
				SendSystemTip(a, hh.Cfg, "心法熟练度不足。")
				return
			}
			st.Xinfa.Exp -= need
			st.Xinfa.Levels[id] = lv + 1
			hh.sendLearnSkill(a, def, lv+1, capLevel)
			// 升级后同步面板的熟练度/需求（客户端 set_skill_data 不刷新顶部熟练度）。
			hh.sendUpdateXinfa(st, a)
			// 心法等级直接决定人物属性（XinfaAttrBonus → mergeXinfaAttrBonus
			// → CharAttributes）。客户端人物属性面板只认 i_attribute 整表，
			// 升级后不重发就会一直显示旧值（用户实证「心法学了但面板属性不涨」）。
			// 复用装备的同一出口重发全量属性。
			sendEquipAttrs(a, st)
		}, true
	}}
}

// 1455 exchange_shengwang：声望兑换熟练度（1 声望 = 10 熟练）。
func xinfaExchangeHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		amount, ok := xinfaArgUint32(args, 0)
		if !ok || amount == 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			if amount > st.Xinfa.ShengWang {
				SendSystemTip(a, hh.Cfg, "声望不足。")
				return
			}
			gain := uint64(amount) * uint64(fs2server.XinfaShengWangPerExp)
			if uint64(st.Xinfa.Exp)+gain > uint64(xinfaExpCeiling) {
				SendSystemTip(a, hh.Cfg, "心法熟练度已达上限。")
				return
			}
			st.Xinfa.ShengWang -= amount
			st.Xinfa.Exp += uint32(gain)
			hh.sendUpdateXinfa(st, a)
		}, true
	}}
}

// 1457 reset_skill：消耗清心丹重置全部心法，返还已投入熟练度。
func xinfaResetHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			need := st.XinfaQingxinNeedValue()
			if need <= 0 {
				return
			}
			// 清心丹：优先高级（ZH00580），不足再普通（ZH00516）。
			if err := ConsumeItem(a, hh.Cfg, fs2server.XinfaItemQingxinHigh, uint32(need)); err != nil {
				if err2 := ConsumeItem(a, hh.Cfg, fs2server.XinfaItemQingxin, uint32(need)); err2 != nil {
					SendSystemTip(a, hh.Cfg, "清心丹数量不足，无法重置心法。")
					return
				}
			}
			// 返还：把当前所有等级按曲线折算成已投入熟练度。
			var refund uint64
			for id, lv := range st.Xinfa.Levels {
				if _, ok := fs2server.XinfaDefByID(id); !ok {
					continue
				}
				for l := int32(0); l < int32(lv); l++ {
					refund += uint64(fs2server.XinfaNeedExp(l))
				}
			}
			st.Xinfa.Levels = map[uint32]uint32{}
			if uint64(st.Xinfa.Exp)+refund > uint64(xinfaExpCeiling) {
				st.Xinfa.Exp = xinfaExpCeiling
			} else {
				st.Xinfa.Exp += uint32(refund)
			}
			hh.sendUpdateXinfa(st, a)
			// 心法等级决定人物属性；重置清空全部等级后必须重发 495，
			// 否则面板仍显示重置前的攻防/五行/暴击。
			sendEquipAttrs(a, st)
			SendSystemTip(a, hh.Cfg, "心法已重置，熟练度已返还。")
		}, true
	}}
}

// 1458 set_auto_use：自动使用心法秘录开关。
func xinfaSetAutoUseHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		set, ok := argInt32(args, 0)
		if !ok || (set != 0 && set != 1) {
			return nil, false
		}
		v := set
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			st.Xinfa.AutoUse = v == 1
			hh.reply(a, fnClientXinfaUpdateAutoUse, []interface{}{v})
		}, true
	}}
}

// 1460 show_shengwang_panel：打开声望兑换面板。
func xinfaShowShengWangHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			hh.reply(a, fnClientXinfaShowShengWang, []interface{}{int32(st.Xinfa.ShengWang)})
		}, true
	}}
}

// 1461 try_wing：心法羽化（20 条心法全部达到当前境界上限才可羽化）。
func xinfaTryWingHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			if st.Xinfa.Wing {
				return
			}
			capLevel := st.XinfaLevelCap()
			for i := range fs2server.XinfaDefs {
				if int32(st.XinfaLevel(fs2server.XinfaDefs[i].ID)) < capLevel {
					SendSystemTip(a, hh.Cfg, "全部心法达到当前境界上限后才能羽化。")
					return
				}
			}
			st.Xinfa.Wing = true
			// 1446 xinfa_active 无参数，客户端据此把英雄属性面板的心法按钮置亮。
			hh.reply(a, fnClientXinfaActive, []interface{}{})
			hh.sendUpdateXinfa(st, a)
			SendSystemTip(a, hh.Cfg, "心法羽化成功！")
		}, true
	}}
}

// 1462 use_cunfang：心法存方（一次性标记，存方后属性加成按存档值固化）。
func xinfaUseCunfangHandler(h xinfaHandler) Handler {
	return xinfaC2S{xinfaHandler: h, parse: func(args []interface{}) (xinfaMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh xinfaHandler) {
			st.Normalize()
			if st.Xinfa.Cunfang {
				return
			}
			st.Xinfa.Cunfang = true
			hh.sendUpdateXinfa(st, a)
			SendSystemTip(a, hh.Cfg, "心法存方成功。")
		}, true
	}}
}

// RegisterXinfaHandlers 把心法 9 条 C2S 登记进 dispatch 表。
//
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），只打日志。
func RegisterXinfaHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	h := xinfaHandler{Cfg: cfg}
	items := []struct {
		fn               string
		minArgs, maxArgs int
		hd               Handler
	}{
		{fnServerXinfaShowPanel, 0, 0, xinfaShowPanelHandler(h)},
		{fnServerXinfaBookRemainCnt, 0, 0, xinfaBookRemainHandler(h)},
		{fnServerXinfaLearnSkill, 1, 1, xinfaLearnHandler(h)},
		{fnServerXinfaExchangeShengW, 1, 1, xinfaExchangeHandler(h)},
		{fnServerXinfaResetSkill, 0, 0, xinfaResetHandler(h)},
		{fnServerXinfaSetAutoUse, 1, 1, xinfaSetAutoUseHandler(h)},
		{fnServerXinfaShowShengWang, 0, 0, xinfaShowShengWangHandler(h)},
		{fnServerXinfaTryWing, 0, 0, xinfaTryWingHandler(h)},
		{fnServerXinfaUseCunfang, 0, 0, xinfaUseCunfangHandler(h)},
	}
	for _, it := range items {
		fi := cfg.ByName(it.fn)
		if fi == nil {
			log.Printf("xinfa: rpc.cfg 缺 %s", it.fn)
			continue
		}
		hd := it.hd
		if c, ok := hd.(xinfaC2S); ok {
			c.op = it.fn
			c.minArgs = it.minArgs
			c.maxArgs = it.maxArgs
			hd = c
		}
		dispatch[fi.ID] = hd
	}
}
