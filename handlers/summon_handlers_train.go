package handlers

// summon_handlers_train.go —— 召唤兽培养/炼妖处理器注册（自 summon.go 的 RegisterSummonHandlers 拆出，语义不变）。

import (
	summonpkg "fs2server/internal/summon"
	"log"

	"fs2server"
)

func registerSummonTrainHandlerSet(reg map[string]Handler, base summonHandler) {
	// 441 summon_exchange_qinmi [summon_id] → 加亲密值，回 418 qinmi_info。
	reg["rpc_server_summon_exchange_qinmi"] = summonC2S{summonHandler: base, op: "rpc_server_summon_exchange_qinmi", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			if real := summonByID(st, id); real != nil {
				real.Qinmi += summonQinmiGain // 待真机调：兑换比例
				s = real
			}
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 442 summon_jinhua [summon_id, kind] → 回 408 jinhua。
	// kind=1 涅槃（品质 +1 + 资质 +10），kind=2 重生进化（仅留痕）。
	reg["rpc_server_summon_jinhua"] = summonC2S{summonHandler: base, op: "rpc_server_summon_jinhua", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		kind, ok2 := argInt32(args, 1)
		if !ok1 || !ok2 || (kind != 1 && kind != 2) {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			// 约定：id 查不到也要回包（TestSummonMissingIDStillReplies），绝不静默无响应；
			// 但不得用临时空实例进入业务分支（会误扣材料/误判品质），也不改写其它宠。
			// 仅保留 id=0 的旧客户端兼容（落到主宠），正数 id 不存在直接回 408。
			s := summonByID(st, id)
			if s == nil && id == 0 {
				s = primarySummon(st)
			}
			if s == nil {
				hh.reply(a, fnClientSummonJinhua, []interface{}{int32(id)})
				return
			}
			// kind 语义（客户端 summon_refine_panel_2.lua.dec:217 传 1，
			// summon_rebirth_panel_2.lua.dec:188 传 2）：
			//   1 = 涅槃：品质档 1→2→3→4，同时所有资质上限各 +10；
			//   2 = 重生进化：只留痕（外形变更待后续）。
			// 旧实现对两者不做区分、且完全不动 Grow，所以涅槃永远没效果。
			if kind == 1 {
				need := fs2server.SummonNiepanNeed(s.Grow)
				if need <= 0 {
					sendTeamTip(a, hh.Cfg, "灵兽品质已达上限")
					return
				}
				// 涅槃材料按当前品质：普通→凤凰之羽、精良→火凤之羽、珍品→炎凤之血，各 10 个。
				item, alt := summonItemFeather, summonItemFeatherAlt
				switch s.Grow {
				case 2:
					item, alt = summonItemFireFeather, summonItemFireFeatherAlt
				case 3:
					item, alt = summonItemFireBlood, summonItemFireBloodAlt
				}
				if !consumeSummonItem(a, hh.Cfg, item, alt, 10) {
					sendTeamTip(a, hh.Cfg, "涅槃材料不足。")
					return
				}
				// 每次涅槃 +10 进度，累计到 need 才提升品质并清零。
				s.Usefeather += 10
				if int32(s.Usefeather) >= need {
					s.Usefeather = 0
					s.OldTypeID = s.TypeID
					s.Grow++
					fs2server.SummonNiepanTalents(s)
					log.Printf("summon: uid=%d 涅槃 id=%d grow=%d", st.UID, id, s.Grow)
				} else {
					log.Printf("summon: uid=%d 涅槃进度 id=%d %d/%d", st.UID, id, s.Usefeather, need)
				}
			} else if summonByID(st, id) != nil {
				// 重生进化：同种族同类型升到下一档造型，按新 typeid 重算属性与形象。
				next, ok := summonpkg.NextSummonShape(s.TypeID)
				if !ok {
					sendTeamTip(a, hh.Cfg, "该灵兽没有可进化的造型")
					return
				}
				// 进化材料：稀有 50/珍品 100 凤凰之羽，连城 100 火凤之羽。
				item, alt := summonItemFeather, summonItemFeatherAlt
				amount := uint32(50)
				switch summonpkg.SummonProp(next).Rarity {
				case 3:
					amount = 100
				case 4:
					item, alt, amount = summonItemFireFeather, summonItemFireFeatherAlt, 100
				}
				if !consumeSummonItem(a, hh.Cfg, item, alt, amount) {
					sendTeamTip(a, hh.Cfg, "重生材料不足。")
					return
				}
				oldType := s.TypeID
				s.TypeID = next
				fs2server.ApplySummonGrowth(s)
				// ApplySummonGrowth 内部会把 OldTypeID 设为当前 TypeID，这里覆盖回旧造型。
				s.OldTypeID = oldType
				log.Printf("summon: uid=%d 重生进化 id=%d %d→%d resid=%d", st.UID, id, oldType, next, s.Resid)
			}
			hh.reply(a, fnClientSummonJinhua, []interface{}{int32(id)})
			// 只有真正改过数据（id 命中）才补 406 刷新面板；
			// 缺失 id 的兜底路径只回 408，否则会多一帧破坏既有契约测试。
			if summonByID(st, id) != nil {
				hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
				if kind == 1 {
					// 411 刷新涅槃进度条（use_feather_count）与下一次预览。
					hh.reply(a, fnClientSummonNiepanSectionInfo, []interface{}{
						int32(id), fs2server.SummonNiepanUsed(s),
						summonZZMaxMap(s), summonZZMaxMapPreview(s),
					})
				}
			}
		}, true
	}}

	// 443 summon_lianyao [id] → 重随资质/慧根（不低于上限 80%），扣炼妖石 1 个，
	// 回 427（v_talent）预览包；仅确认 463 才回 425 正式资质 + 406 派生属性。
	//
	// 旧实现是「Grade+=1 + 重算属性」，既不改资质也不扣材料（反馈第 3 条）。
	// 炼妖不应提升等级——等级只由经验成长。
	reg["rpc_server_summon_lianyao"] = summonC2S{summonHandler: base, op: "rpc_server_summon_lianyao", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if err := ConsumeItem(a, hh.Cfg, summonItemLianyao, summonLianyaoCost); err != nil {
					itemUseTip(a, hh.Cfg, "炼妖石不足，无法炼妖。")
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
					return
				}
				// 只算不落库：新资质先进草稿，463 确认「替换」时才写回实例。
				// 客户端确认面板明确提示「关闭会导致新属性无法保存」，先落库会
				// 让玩家以为放弃了、实际已改（重登才发现，炼妖石也白扣）。
				// 随机基准取同宠草稿（面板当前显示值），锁定项才能保住玩家
				// 刚刷出来的数（见 summonTalentBase）。
				base := summonTalentBase(st, s)
				draft := fs2server.RollSummonTalentDraft(&base, false, nil)
				fs2server.SetSummonTalentDraft(st, draft)
				s.Lianyao += summonLianyaoCost
				// 活动面板「灵兽炼妖」普通炼妖计 1 点（1 点 = 1 颗炼妖石）。
				fs2server.ActivityProgress(st, fs2server.ActivitySummonLianyao, 1)
				// 回 427（v_talent）而不是 406：客户端靠它把新资质写进 iZZ*_tmp
				// 并打开「炼妖确认」面板做新旧对比（net/summon.lua:521）。
				// 这里不能同时推 406——否则客户端正式字段先被改成新值，
				// 对比面板的旧值/新值会变成一样，玩家看到"没有变化"。
				preview := draft.Preview(s)
				hh.reply(a, fnClientSummonVTalent, []interface{}{int32(id), summonTalentMap(&preview)})
				return
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 444 summon_mythic [summon_id, 占位] → 改 Rarity，回 410 的 0 参数纯 fid 帧。
	reg["rpc_server_summon_mythic"] = summonC2S{summonHandler: base, op: "rpc_server_summon_mythic", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				s.Rarity = summonMythicRarity // 待真机调：神话品级数值
			}
			hh.reply(a, fnClientSummonMythic, []interface{}{})
		}, true
	}}

	// 445 summon_niepan_section_info [summon_id] → 411 = id + 占位 + 2×struct69。
	reg["rpc_server_summon_niepan_section_info"] = summonC2S{summonHandler: base, op: "rpc_server_summon_niepan_section_info", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			// cur 是当前资质上限（图鉴 max_zz_* × 成长档缩放），next 是成长档 +1
			// 后的上限；客户端把 cur 直接作为面板资质上限显示，并用两者对比画涅槃进度。
			cur := summonZZMaxMap(s)
			next := summonZZMaxMapPreview(s)
			used := fs2server.SummonNiepanUsed(s)
			hh.reply(a, fnClientSummonNiepanSectionInfo, []interface{}{
				int32(id), used, cur, next,
			})
		}, true
	}}

	// 446 summon_pawn [summon_id] → 回 416 pawninfo（struct63）。
	reg["rpc_server_summon_pawn"] = summonC2S{summonHandler: base, op: "rpc_server_summon_pawn", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				return
			}
			// 存入仓库：Pos 置 0（0 = 仓库态，见 state.go 的 Pos 语义）。
			// 客户端靠回包分流：415 pawndel 把它从携带列表删掉，
			// 416 pawninfo 再把它放进仓库列表（character.set_storage_summon_prop）。
			if st.FightSummonID == s.SummonID {
				fs2server.ClearFightSummon(st, s.SummonID)
				hh.reply(a, fnClientSetSummonFight, []interface{}{int32(0)})
			}
			s.Pos = 0
			hh.reply(a, fnClientSummonPawndel, []interface{}{int32(id)})
			hh.reply(a, fnClientSummonPawninfo, []interface{}{
				summonStructMap(st, s), summonSkillMap(s),
			})
			log.Printf("summon: uid=%d 存入仓库 id=%d", st.UID, id)
		}, true
	}}

	// 447 summon_pawnlist [0 参] → 回 413 容量帧（②修复：战斗开始时错误弹出
	// 灵兽寄存菜单）。旧实现回 414 pawn_panel——rpc_client_summon_pawn_panel
	// 客户端无条件 panel.open；而 summon_storage_panel.init（面板每次创建时）
	// 会发 447，get_panel 是惰性创建（context2.lua.dec:1982，不带 only_get 就
	// new+init），home_mgr.leave 关面板时先 get_panel 再 close——创建瞬间发
	// 447，服务端回 414 又把刚创建的面板打开，表现成"离开家园/战斗开始时
	// 寄存菜单凭空弹出"。寄存列表数据由面板 init 自取本地
	// （get_storage_summon_prop_list），447 只需回容量（413 只 set_capacity，
	// 不触发 open；容量 4 = 面板 _capactiy 默认值）。
	reg["rpc_server_summon_pawnlist"] = summonC2S{summonHandler: base, op: "rpc_server_summon_pawnlist", minArgs: 0, maxArgs: 0, parse: func(args []interface{}) (summonMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonPawnMaxamount, []interface{}{int32(4)})
		}, true
	}}

	// 448 summon_qinmi_info [summon_id] → 418 qinmi_info = id + int32 数组。
	reg["rpc_server_summon_qinmi_info"] = summonC2S{summonHandler: base, op: "rpc_server_summon_qinmi_info", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 449 summon_qinmi_set_wuxing [summon_id, wuxing:int32数组] → 回 418。
	// 五行与亲密值的换算没有配置依据，这里只确认请求并回当前快照（待真机调）。
	reg["rpc_server_summon_qinmi_set_wuxing"] = summonC2S{summonHandler: base, op: "rpc_server_summon_qinmi_set_wuxing", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		// 449 正常带 (summon_id, wuxing[])，必须存在且为 int32 数组。
		if _, okList := summonStrictInt32List(args, 1, true, 8); !okList {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 450 summon_redeem [summon_id] → 取回典当灵兽，回 406。
	reg["rpc_server_summon_redeem"] = summonC2S{summonHandler: base, op: "rpc_server_summon_redeem", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				return
			}
			// 从仓库取回：分配一个空闲携带栏位，再回 406 让客户端放进携带列表。
			s.Pos = nextFreeSummonPos(st, s.SummonID)
			hh.reply(a, fnClientSummonPawndel, []interface{}{int32(id)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
			log.Printf("summon: uid=%d 从仓库取回 id=%d pos=%d", st.UID, id, s.Pos)
		}, true
	}}

	// 451 summon_rename [summon_id, name] → 改 Name，回 419 rename = id + name。
	reg["rpc_server_summon_rename"] = summonC2S{summonHandler: base, op: "rpc_server_summon_rename", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		name, ok2 := summonArgString(args, 1)
		if !ok1 || !ok2 || name == "" || len(name) > 64 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				s.Name = name
			}
			hh.reply(a, fnClientSummonRename, []interface{}{int32(id), name})
		}, true
	}}
}
