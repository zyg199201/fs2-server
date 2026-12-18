package handlers

// neidan_handlers.go —— 内丹处理器注册与槽位操作（由 neidan.go 拆分，仅文件组织调整，语义不变）。

import (
	neidancfg "fs2server/internal/neidan"
	proto "fs2server/internal/protocol"
	"log"
	"strconv"

	"fs2server"
)

// ---- 12 条 C2S handler ----

// RegisterNeidanHandlers 把 12 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterFabaoHandlers 同策略）。
func RegisterNeidanHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := neidanHandler{Cfg: cfg}
	reg := map[string]Handler{}

	// 1533 auto_lianhua [0 参] → 一键炼化：重复「凡火起炼到断火」的流程，
	// 生成数量按内丹包裹已开孔位（空位）决定（用户口径 2026-12-12：
	// 孔位没开启时按包裹孔位数量生成，能放几个炼几个）。
	reg["rpc_server_neidan_auto_lianhua"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_auto_lianhua", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			var slot *fs2server.NeidanSlot
			count := 0
			cap := int(fs2server.NeidanCapOf(st))
			if cap == 0 {
				// 一格都没开启：不凭空生成，先让玩家去内丹面板开格。
				sendTeamTip(a, hh.Cfg, "请先开启内丹孔位")
			}
		outer:
			for count < cap {
				step := int32(1) // 每轮从凡火起炼
				for {
					s, ok := neidanProduceHero(st, step)
					if !ok {
						// 孔位已满 / 配置不可用：结束本次一键炼化。
						if count == 0 {
							sendTeamTip(a, hh.Cfg, "内丹包裹已满")
						}
						break outer
					}
					slot = s
					count++
					if count >= cap {
						break outer
					}
					step = neidanNextStep(step)
					if step == 1 {
						break // 升档失败（断火）→ 开下一轮
					}
				}
			}
			log.Printf("neidan: auto_lianhua uid=%d produced=%d cap=%d", st.UID, count, cap)
			// 一键炼化结束一律回到凡火，客户端显示「本次炼化结束」。
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{int32(1)})
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if slot != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, slot.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1534 buy_lianhua [0 参] → 扣 Cash 并回 1519 buy_lianhua_info（3 值）。
	reg["rpc_server_neidan_buy_lianhua"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_buy_lianhua", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if st != nil && st.Cash >= neidanBuyLianhuaCash {
				fs2server.DeductCash(st, neidanBuyLianhuaCash) // 待真机调：购买单价
			}
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
		}, true
	}}

	// 1535 can_auto_lianhua [0 参] → 1520 = 1 值（1=可一键炼化）。
	reg["rpc_server_neidan_can_auto_lianhua"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_can_auto_lianhua", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanCanAutoLianhua, []interface{}{int32(1)})
		}, true
	}}

	// 1536 drag [内丹id, owner_id, idx] → 校验后改归属/槽位，同步目标与源 owner。
	reg["rpc_server_neidan_drag"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_drag", minArgs: 3, maxArgs: 3, parse: func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		rawOwner, ok2 := argInt32(args, 1)
		idx, ok3 := argInt32(args, 2)
		if !ok1 || !ok2 || !ok3 || idx < 0 {
			return nil, false
		}
		if idx == 0 {
			idx = 1 // 容错：部分入口按 0 起格子索引传
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			ownerID, okOwner := neidanResolveOwner(st, rawOwner)
			log.Printf("neidan: drag uid=%d id=%d rawOwner=%d owner=%d idx=%d found=%v okOwner=%v",
				st.UID, id, rawOwner, ownerID, idx, s != nil, okOwner)
			if s == nil {
				if okOwner {
					hh.syncOwner(a, st, ownerID)
				}
				return
			}
			if !okOwner || idx > fs2server.NeidanOwnerCap(st, ownerID) {
				hh.syncOwner(a, st, s.OwnerID)
				return
			}
			oldOwner, oldPos := s.OwnerID, s.Pos
			// 拖到另一枚内丹上：拖拽的是副丹，目标格是主丹。
			// 经验球/经验珠被任意普通内丹吞噬，加固定经验；
			// 同名普通内丹按累计经验合并。两种情况都删除副丹。
			// 拖到另一枚内丹上：默认「目标格为主丹、拖拽方为副丹」，
			// 但用户口径 2026-12-13：同类型合并时品质高（grow 大）的当主丹（吸收方）——
			// 玩家把高品质拖到低品质上时，自动改为高品质吸收低品质。
			if other := neidanSlotAt(st, ownerID, idx); other != nil && other.ID != s.ID {
				subCfg, subOK := neidancfg.NeidanItem(s.TypeID)
				mainCfg, mainOK := neidancfg.NeidanItem(other.TypeID)
				subIsOrb := subOK && subCfg.FeedExp > 0
				mainIsOrb := mainOK && mainCfg.FeedExp > 0

				mainSlot, subSlot := other, s
				switch {
				case subIsOrb && !mainIsOrb:
					// 经验球拖到普通丹上：目标普通丹吸收（原逻辑）。
				case !subIsOrb && mainIsOrb:
					// 普通丹拖到经验球上：普通丹（拖拽方）吸收球。
					mainSlot, subSlot = s, other
				case !subIsOrb && !mainIsOrb && subCfg.Grow > mainCfg.Grow:
					// 普通丹互合：品质高的（拖拽方）吸收品质低的（目标）。
					mainSlot, subSlot = s, other
				}

				mCfg, _ := neidancfg.NeidanItem(mainSlot.TypeID)
				sCfg, _ := neidancfg.NeidanItem(subSlot.TypeID)
				var gain uint64
				var doMerge bool
				switch {
				case sCfg.FeedExp > 0 && mCfg.FeedExp == 0:
					gain, doMerge = sCfg.FeedExp, true // 经验球喂给普通内丹
				case sCfg.FeedExp == 0 && mCfg.FeedExp == 0:
					// 普通内丹一律合并：同名直接合；不同名由客户端弹框确认后才发请求，经验按 80% 结算。
					gain, doMerge = neidanMergeGain(subSlot, neidanSameType(mainSlot, subSlot)), true
				}
				if doMerge {
					mainID, subID, subOwner := mainSlot.ID, subSlot.ID, subSlot.OwnerID
					mainSlot.Exp = neidanClampExp(uint64(mainSlot.Exp) + gain)
					neidanApplyExp(mainSlot)
					mainExp, mainLevel, mainOwner := mainSlot.Exp, mainSlot.Level, mainSlot.OwnerID
					// neidanRemoveByID 会原地复用底层数组，指针随后失效，必须提前存值。
					fs2server.SetNeidanPack(st, neidanRemoveByID(st.NeidanPack, subID))
					log.Printf("neidan: drag merge uid=%d sub=%d main=%d gain=%d exp=%d lvl=%d owner=%d",
						st.UID, subID, mainID, gain, mainExp, mainLevel, mainOwner)
					hh.reply(a, fnClientNeidanDel, neidanDelValues(subOwner, []uint32{subID}))
					hh.syncOwner(a, st, ownerID)
					if oldOwner != ownerID {
						hh.syncOwner(a, st, oldOwner)
					}
					hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, mainID))
					hh.pushSummonInfo(a, st, ownerID)
					hh.pushSummonInfo(a, st, oldOwner)
					return
				}
			}
			if ownerID != heroNeidanOwnerID {
				// 拖到灵兽与右键装备同一套规则。
				pos, ok := neidanEquipCheck(st, s, ownerID)
				if !ok {
					hh.syncOwner(a, st, oldOwner)
					if oldOwner != ownerID {
						hh.syncOwner(a, st, ownerID)
					}
					log.Printf("neidan: 拖拽装备被拒绝 uid=%d id=%d summon=%d", st.UID, s.ID, ownerID)
					return
				}
				_ = pos // 拖拽尊重玩家指定格（已校验在 cap 内）
			}
			if other := neidanSlotAt(st, ownerID, idx); other != nil && other.ID != s.ID {
				if ownerID == oldOwner {
					other.Pos = oldPos
				} else {
					other.OwnerID = oldOwner
					other.Pos = oldPos
					if other.Pos > fs2server.NeidanOwnerCap(st, oldOwner) {
						other.Pos = fs2server.NeidanFreePos(st, oldOwner)
					}
				}
			}
			s.OwnerID, s.Pos = ownerID, idx
			hh.syncOwner(a, st, ownerID)
			if oldOwner != ownerID {
				hh.syncOwner(a, st, oldOwner)
			}
			// 内丹增减会改变灵兽属性：重推 406 让已打开的面板立即刷新。
			hh.pushSummonInfo(a, st, ownerID)
			hh.pushSummonInfo(a, st, oldOwner)
		}, true
	}}

	// 1537 lianhua [idx] → 按当前火焰档炼化内丹，并按概率开启下一档真火。
	reg["rpc_server_neidan_lianhua"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_lianhua", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 1 {
			return nil, false
		}
		if idx > neidanMaxStep {
			idx = neidanMaxStep
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			step := idx
			slot, ok := neidanProduceHero(st, step)
			if !ok {
				// 背包满/配置不可用：本次不推进火焰，保持当前档让玩家可重试。
				hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{step})
				hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
				hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
				return
			}
			next := neidanNextStep(step)
			log.Printf("neidan: lianhua uid=%d step=%d next=%d type=%d", st.UID, step, next, slot.TypeID)
			// 活动面板「免费炼化内丹」：每成功炼化一次计 1 次（act_acount=15）。
			// 现状炼化本身不扣元宝（1524 的 50 只是面板展示价，没有扣减路径），
			// 所以这里只计数、不新增扣费，避免凭空加一条经济规则。
			fs2server.ActivityProgress(st, fs2server.ActivityNeidanLianhua, 1)
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{next})
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, slot.ID))
		}, true
	}}

	// 1538 lianhua_info [0 参] → 面板初始化：1519 + 1524 + 1525 + 1526 + 1527 + 1518。
	reg["rpc_server_neidan_lianhua_info"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_lianhua_info", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{int32(1)})
			// 客户端不会主动发 1535 询问，打开面板时直接允许一键炼化，按钮才会显示。
			hh.reply(a, fnClientNeidanCanAutoLianhua, []interface{}{int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
		}, true
	}}

	// 1539 merge_all [0 参] → 同类型只留最高等级主丹，吸收其余经验。
	reg["rpc_server_neidan_merge_all"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_merge_all", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			var removed []uint32
			var main *fs2server.NeidanSlot
			if st != nil {
				// 按「内丹名」分组：同名有 4 个品质档（如 ND01001/ND02001/ND03001/
				// ND04001 都叫气吞山河），玩家视角是同一类型，必须能互相合并。
				groups := map[string][]int{}
				for i := range st.NeidanPack {
					s := &st.NeidanPack[i]
					if s.OwnerID != heroNeidanOwnerID {
						continue
					}
					cfg, hasCfg := neidancfg.NeidanItem(s.TypeID)
					if hasCfg && cfg.FeedExp > 0 {
						continue // 经验球只能手动拖拽吞噬，不参与一键合并
					}
					key := "t:" + strconv.FormatUint(uint64(s.TypeID), 10)
					if hasCfg && cfg.Name != "" {
						key = "n:" + cfg.Name
					}
					groups[key] = append(groups[key], i)
				}
				drop := map[uint32]bool{}
				for _, idxs := range groups {
					if len(idxs) < 2 {
						continue
					}
					best := idxs[0]
					for _, j := range idxs[1:] {
						if neidanBetter(st.NeidanPack[j], st.NeidanPack[best]) {
							best = j
						}
					}
					exp := uint64(st.NeidanPack[best].Exp)
					for _, j := range idxs {
						if j == best {
							continue
						}
						exp += neidanMergeGain(&st.NeidanPack[j], true)
						drop[st.NeidanPack[j].ID] = true
						removed = append(removed, st.NeidanPack[j].ID)
					}
					st.NeidanPack[best].Exp = neidanClampExp(exp)
					neidanApplyExp(&st.NeidanPack[best])
				}
				if len(drop) > 0 {
					kept := st.NeidanPack[:0]
					for _, s := range st.NeidanPack {
						if drop[s.ID] {
							continue
						}
						kept = append(kept, s)
					}
					fs2server.SetNeidanPack(st, kept)
				}
				if len(removed) > 0 {
					main = neidanFirstOfOwner(st, heroNeidanOwnerID)
				}
				log.Printf("neidan: merge_all uid=%d hero=%d removed=%d", st.UID,
					len(neidanSlotsOfOwner(st, heroNeidanOwnerID)), len(removed))
			}
			hh.reply(a, fnClientNeidanDel, neidanDelValues(heroNeidanOwnerID, removed))
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if main != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, main.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1540 open_pack [idx] → 扩容英雄内丹格（不扣费），回 1527 + 1518。
	reg["rpc_server_neidan_open_pack"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_open_pack", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 0 {
			return nil, false
		}
		if idx == 0 {
			idx = 1 // 容错：部分入口按 0 起格子索引传
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if st != nil {
				if idx > fs2server.NeidanMaxCap {
					idx = fs2server.NeidanMaxCap
				}
				if idx > st.NeidanCap {
					fs2server.SetNeidanCap(st, idx)
				}
			}
			hh.syncOwner(a, st, heroNeidanOwnerID)
		}, true
	}}

	// 1541 pack_info [owner_id]（-1=英雄，其余=summon_id）→ 1527 + 1518 + 1530。
	reg["rpc_server_neidan_pack_info"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_pack_info", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (neidanMutate, bool) {
		rawOwner, ok := argInt32(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			ownerID, okOwner := neidanResolveOwner(st, rawOwner)
			if !okOwner {
				log.Printf("neidan: pack_info 未知 owner uid=%d raw=%d", st.UID, rawOwner)
				hh.syncOwner(a, st, rawOwner)
				return
			}
			hh.syncOwner(a, st, ownerID)
			if first := neidanFirstOfOwner(st, ownerID); first != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, first.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1542 right_click_summ_neidan [内丹id] → 从灵兽取回英雄背包；英雄满格则复位。
	reg["rpc_server_neidan_right_click_summ_neidan"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_right_click_summ_neidan", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (neidanMutate, bool) {
		id, ok := neidanArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			if s == nil {
				hh.syncOwner(a, st, heroNeidanOwnerID)
				return
			}
			pos := fs2server.NeidanFreePos(st, heroNeidanOwnerID)
			if pos > fs2server.NeidanCapOf(st) {
				hh.syncOwner(a, st, heroNeidanOwnerID)
				log.Printf("neidan: 取回失败（英雄包已满）uid=%d id=%d", st.UID, id)
				return
			}
			oldOwner := s.OwnerID
			s.OwnerID, s.Pos = heroNeidanOwnerID, pos
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if oldOwner != heroNeidanOwnerID {
				hh.syncOwner(a, st, oldOwner)
			}
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, id))
			// 灵兽少了一枚内丹，重推 406 刷属性面板。
			hh.pushSummonInfo(a, st, oldOwner)
		}, true
	}}

	// 1543 right_click_user_neidan [内丹id, summon_id] → 按装备规则装到灵兽。
	reg["rpc_server_neidan_right_click_user_neidan"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_right_click_user_neidan", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		rawSummon, ok2 := argInt32(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			summonID, okOwner := neidanResolveOwner(st, rawSummon)
			log.Printf("neidan: equip uid=%d id=%d rawSummon=%d summon=%d found=%v okOwner=%v",
				st.UID, id, rawSummon, summonID, s != nil, okOwner)
			if s == nil || !okOwner {
				if okOwner {
					hh.syncOwner(a, st, summonID)
				} else {
					hh.syncOwner(a, st, heroNeidanOwnerID)
				}
				return
			}
			pos, ok := neidanEquipCheck(st, s, summonID)
			if !ok {
				hh.syncOwner(a, st, summonID)
				log.Printf("neidan: 装备被拒绝 uid=%d id=%d summon=%d", st.UID, id, summonID)
				return
			}
			oldOwner := s.OwnerID
			s.OwnerID, s.Pos = summonID, pos
			hh.syncOwner(a, st, summonID)
			if oldOwner != summonID {
				hh.syncOwner(a, st, oldOwner)
			}
			hh.reply(a, fnClientNeidanPutOnSumm, []interface{}{int32(id)})
			// 装备后重推 406：客户端面板属性随内丹即时变化。
			hh.pushSummonInfo(a, st, summonID)
		}, true
	}}

	// 1544 zhaohuan [flag]（1=元宝，2=召唤符半价）→ 扣费新增内丹，回 1523 + 1531。
	reg["rpc_server_neidan_zhaohuan"] = neidanC2S{neidanHandler: base, op: "rpc_server_neidan_zhaohuan", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (neidanMutate, bool) {
		flag, ok := argInt32(args, 0)
		if !ok || (flag != 1 && flag != 2) {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			cost := neidanZhaohuanYB
			if flag == 2 {
				cost /= 2 // 待真机调
			}
			if st == nil {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			free := fs2server.NeidanFreePos(st, heroNeidanOwnerID)
			if st.Yuanbao < cost || free > fs2server.NeidanCapOf(st) {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			typeID, ok := neidancfg.NeidanRollType(nil)
			if !ok {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			fs2server.DeductYuanbao(st, cost)
			slot := neidanNewSlot(st, typeID, heroNeidanOwnerID, free)
			fs2server.AppendNeidanSlot(st, slot)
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

// neidanBetter 判断 a 是否比 b 更适合当合并主丹：等级高 → 经验多 → ID 小。
func neidanBetter(a, b fs2server.NeidanSlot) bool {
	// 用户口径 2026-12-13：同类型合并优先保留品质（grow）高的，其次等级、经验。
	ga, gb := neidanSlotGrow(a), neidanSlotGrow(b)
	if ga != gb {
		return ga > gb
	}
	if a.Level != b.Level {
		return a.Level > b.Level
	}
	if a.Exp != b.Exp {
		return a.Exp > b.Exp
	}
	return a.ID < b.ID
}

// neidanSlotGrow 内丹品质档（grow 1..4）；配置缺失返回 0。
func neidanSlotGrow(s fs2server.NeidanSlot) uint32 {
	if cfg, ok := neidancfg.NeidanItem(s.TypeID); ok {
		return cfg.Grow
	}
	return 0
}
