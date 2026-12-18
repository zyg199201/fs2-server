package handlers

// summon_handlers_core.go —— 召唤兽核心处理器注册（自 summon.go 的 RegisterSummonHandlers 拆出，语义不变）。

import (
	"log"

	"fs2server"
)

func registerSummonCoreHandlerSet(reg map[string]Handler, base summonHandler) {
	// 429 click_summon [summon_id] → 406 summon_info。
	reg["rpc_server_click_summon"] = summonC2S{summonHandler: base, op: "rpc_server_click_summon", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 430 drop_summon [summon_id] → 删除实例、 clears 出战 id，回 400 summon_del。
	// 客户端前置：安全锁已解锁、角色 ≥15 级、灵兽 ≥21 级或成长档 ≥2 时二次确认。
	// 服务端兜底 15 级；删除后把剩余携带灵兽的 Pos 重排为 1..n 并发 417，
	// 否则 Pos 空洞会让客户端 insert_item(pos-1) 落错栏位（main_panel 按 iPos 排序）。
	reg["rpc_server_drop_summon"] = summonC2S{summonHandler: base, op: "rpc_server_drop_summon", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if st.Level < 15 {
				// 客户端已拦截并提示，这里只兜底，不改档也不回包。
				log.Printf("summon: uid=%d 放生被拒（等级 %d < 15）", st.UID, st.Level)
				return
			}
			if i := summonIndexOf(st, id); i >= 0 {
				fs2server.RemoveSummonAt(st, i)
			}
			if st.FightSummonID == id {
				fs2server.SetFightSummonID(st, 0)
				if p := primarySummon(st); p != nil {
					fs2server.SetFightSummonID(st, p.SummonID)
				}
			}
			hh.reply(a, fnClientSummonDel, []interface{}{int32(id)})
			summonCompactPos(st, a, hh)
		}, true
	}}

	// 431 other_summon_info [other_uid] → 394 other_summon_info（9 个上线值）。
	// #72 注记（primary 冒充，架构限制）：语义应回「对方出战宠」，当前回的是
	// 自己的 primarySummon——fs2server 无全局 actor/PlayerState 索引（每玩家
	// 独立 actor goroutine，跨玩家读需注册表+锁），接入跨玩家数据通路后改为
	// 取对方 FightSummonID 实例快照。
	reg["rpc_server_other_summon_info"] = summonC2S{summonHandler: base, op: "rpc_server_other_summon_info", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		uid, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientOtherSummonInfo, otherSummonInfoValues(st, uid, primarySummon(st)))
		}, true
	}}

	// 432 set_summon_fight [summon_id, 0=取消] → 改 FightSummonID，回 395。
	// 这是战斗带宠物的唯一入口。
	reg["rpc_server_set_summon_fight"] = summonC2S{summonHandler: base, op: "rpc_server_set_summon_fight", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if id != 0 && summonByID(st, id) == nil {
				return
			}
			fs2server.SetFightSummonID(st, id)
			hh.reply(a, fnClientSetSummonFight, []interface{}{int32(id)})
		}, true
	}}

	// 895 set_train_summon [summon_id, train_type] → 回 892 同步万兽鼎面板。
	// 三类型仅在玩家境界≥4 显示（客户端 exp_choose）；不足时拒绝且不改档。
	// train_type：1 获得经验 / 2 获得亲密 / 3 存储经验。
	reg["rpc_server_set_train_summon"] = summonC2S{summonHandler: base, op: "rpc_server_set_train_summon", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		sid, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		tid, ok := summonArgID(args, 1)
		if !ok || tid < 1 || tid > 3 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			t := tid
			if t < 1 || t > 3 {
				t = 1
			}
			cur := st.TrainType
			if cur < 1 || cur > 3 {
				cur = 1
			}
			if st.JIngjie < 4 {
				// 境界不足：不改档，回当前状态让面板复位。
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(st.TrainSummonID), int32(cur)})
				return
			}
			if sid == 0 {
				fs2server.SetTrainSummon(st, 0, t)
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(0), int32(t)})
				return
			}
			if summonByID(st, sid) == nil {
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(st.TrainSummonID), int32(cur)})
				return
			}
			fs2server.SetTrainSummon(st, sid, t)
			hh.reply(a, fnClientTrainSummon, []interface{}{int32(sid), int32(t)})
		}, true
	}}

	// 433 set_summon_show [summon_id] → 记录展示中的灵兽，回 396。
	// PetIcon 目前没有其他消费方，先复用为展示实例 id（待真机核对语义）。
	reg["rpc_server_set_summon_show"] = summonC2S{summonHandler: base, op: "rpc_server_set_summon_show", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			fs2server.SetPetIcon(st, int32(id))
			hh.reply(a, fnClientSetSummonShow, []interface{}{int32(id)})
		}, true
	}}

	// 434 shoulong_renew [shoulong_id] → 回 397 的 0 参数纯 fid 帧。
	reg["rpc_server_shoulong_renew"] = summonC2S{summonHandler: base, op: "rpc_server_shoulong_renew", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		if _, ok := summonArgID(args, 0); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientShoulongRenew, []interface{}{})
		}, true
	}}

	// 435 shoulong_skills [兽笼道具实例 id] → 398 = id + show_type + struct66。
	// 技能兑换面板据此展示该兽笼可兑换的技能（与 456 同源 ShoulongSkillList）。
	reg["rpc_server_shoulong_skills"] = summonC2S{summonHandler: base, op: "rpc_server_shoulong_skills", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if cType := itemCType(st, id); cType != "" {
				if list := fs2server.ShoulongSkillList(st, id, cType); len(list) > 0 {
					preview := &fs2server.SummonInstance{SkillLib: list}
					hh.reply(a, fnClientShoulongSkills, []interface{}{
						int32(id), int32(0), summonSkillMap(preview),
					})
					return
				}
			}
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientShoulongSkills, []interface{}{
				int32(id), int32(0), summonSkillMap(s),
			})
		}, true
	}}

	// 436 summon_change_resid [summon_id, resid] → 改 Resid，回 406。
	reg["rpc_server_summon_change_resid"] = summonC2S{summonHandler: base, op: "rpc_server_summon_change_resid", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		resid, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if s.Resid != resid {
					// 客户端重生降级路径固定消耗 1 根凤凰之羽。
					if !consumeSummonItem(a, hh.Cfg, summonItemFeather, summonItemFeatherAlt, 1) {
						sendTeamTip(a, hh.Cfg, "凤凰之羽不足，无法重生。")
						return
					}
					s.Resid = resid
				}
			}
			// id 不存在也回一份快照，避免客户端面板停在等待应答。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 437 summon_egg_batch_new [蛋实例 id] → 401 = id + 6 只候选 + renew_count。
	// 批量刷新一次扣 10 根凤凰之羽（客户端 _need_count=10）。
	reg["rpc_server_summon_egg_batch_new"] = summonC2S{summonHandler: base, op: "rpc_server_summon_egg_batch_new", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			cType := itemCType(st, eggID)
			if _, ok := fs2server.EggItem(cType); !ok {
				hh.reply(a, fnClientSummonEggBatchNew, []interface{}{int32(eggID), []interface{}{}, int32(0)})
				return
			}
			if !consumeSummonItem(a, hh.Cfg, summonItemFeather, summonItemFeatherAlt, 10) {
				sendTeamTip(a, hh.Cfg, "凤凰之羽不足")
				return
			}
			rolls := fs2server.EggRolls(cType, 6)
			st.EggPets[eggID] = rolls
			infos := make([]interface{}, 0, len(rolls))
			for i := range rolls {
				infos = append(infos, eggInfoMap(&rolls[i]))
			}
			hh.reply(a, fnClientSummonEggBatchNew, []interface{}{int32(eggID), infos, int32(0)})
			log.Printf("summon: uid=%d 蛋批量刷新 %s 候选=%d", st.UID, cType, len(rolls))
		}, true
	}}

	// 438 summon_egg_get_summon [蛋实例 id, idx] → 取出第 idx 只候选（0=第 1 只），
	// 创建灵兽、扣蛋、回 406；idx 来自批量面板选中的那格。
	reg["rpc_server_summon_egg_get_summon"] = summonC2S{summonHandler: base, op: "rpc_server_summon_egg_get_summon", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		idx, ok := summonArgID(args, 1)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			cType := itemCType(st, eggID)
			if _, ok := fs2server.EggItem(cType); !ok {
				// 非蛋：保持旧兜底，回当前灵兽快照避免客户端卡住。
				hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, eggID)))
				return
			}
			if !fs2server.CanAddSummon(st) {
				sendTeamTip(a, hh.Cfg, "灵兽栏已满")
				return
			}
			rolls := st.EggPets[eggID]
			pick := int(idx) - 1
			if idx == 0 {
				pick = 0
			}
			if pick < 0 || pick >= len(rolls) {
				// 没有预览（或索引越界）时现生成一只，保证点击必定有结果。
				rolls = fs2server.EggRolls(cType, 1)
				pick = 0
			}
			if len(rolls) == 0 {
				return
			}
			roll := rolls[pick]
			if err := ConsumeItemPrefer(a, hh.Cfg, cType, 1, preferToUint(int32(eggID))); err != nil {
				log.Printf("summon: uid=%d 扣蛋失败 %s: %v", st.UID, cType, err)
				return
			}
			if grantEggSummon(st, a, hh, roll) == nil {
				return
			}
			delete(st.EggPets, eggID)
			log.Printf("summon: uid=%d 蛋开出 %s idx=%d typeid=%d", st.UID, cType, idx, roll.TypeID)
		}, true
	}}

	// 439 summon_egg_open_batch_panel [蛋实例 id] → 401 = id + 6 只候选（打开批量面板）。
	// 候选落 EggPets，438 按 idx 取出；不扣费（刷新才扣凤凰之羽）。
	reg["rpc_server_summon_egg_open_batch_panel"] = summonC2S{summonHandler: base, op: "rpc_server_summon_egg_open_batch_panel", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			cType := itemCType(st, eggID)
			if _, ok := fs2server.EggItem(cType); !ok {
				// 非蛋兜底：保持旧的单只预览（412）。
				hh.reply(a, fnClientSummonOpenEggPanel, []interface{}{
					int32(eggID), summonInfoTypeMap(primarySummon(st)), int32(0), int32(0),
				})
				return
			}
			rolls := st.EggPets[eggID]
			if len(rolls) != 6 {
				rolls = fs2server.EggRolls(cType, 6)
				st.EggPets[eggID] = rolls
			}
			infos := make([]interface{}, 0, len(rolls))
			for i := range rolls {
				infos = append(infos, eggInfoMap(&rolls[i]))
			}
			hh.reply(a, fnClientSummonEggBatchNew, []interface{}{int32(eggID), infos, int32(0)})
		}, true
	}}

	// 440 summon_element [summon_id] → 402 summon_element = id + struct64。
	reg["rpc_server_summon_element"] = summonC2S{summonHandler: base, op: "rpc_server_summon_element", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonElement, []interface{}{int32(id), summonElementMap(st, s)})
		}, true
	}}
}
