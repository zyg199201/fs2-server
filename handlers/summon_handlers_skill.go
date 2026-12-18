package handlers

// summon_handlers_skill.go —— 召唤兽技能处理器注册（自 summon.go 的 RegisterSummonHandlers 拆出，语义不变）。

import (
	summonpkg "fs2server/internal/summon"
	"log"

	"fs2server"
)

func registerSummonSkillHandlerSet(reg map[string]Handler, base summonHandler) {
	// 452 summon_renew_egg [egg_id] → 回 412 蛋批量面板。
	// 452 summon_renew_egg [蛋实例 id] → 刷新单只候选并回 412（扣 1 根凤凰之羽）。
	reg["rpc_server_summon_renew_egg"] = summonC2S{summonHandler: base, op: "rpc_server_summon_renew_egg", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			cType := itemCType(st, eggID)
			rolls := fs2server.EggRolls(cType, 1)
			if len(rolls) == 0 {
				// 非蛋/配置缺失：保持旧兜底，避免面板停在等待应答。
				hh.reply(a, fnClientSummonOpenEggPanel, []interface{}{
					int32(eggID), summonInfoTypeMap(primarySummon(st)), int32(0), int32(0),
				})
				return
			}
			if !consumeSummonItem(a, hh.Cfg, summonItemFeather, summonItemFeatherAlt, 1) {
				sendTeamTip(a, hh.Cfg, "凤凰之羽不足")
				return
			}
			st.EggPets[eggID] = rolls
			hh.reply(a, fnClientSummonOpenEggPanel, []interface{}{
				int32(eggID), eggInfoMap(&rolls[0]), int32(0), int32(0),
			})
			log.Printf("summon: uid=%d 蛋刷新 %s typeid=%d", st.UID, cType, rolls[0].TypeID)
		}, true
	}}

	// 453 summon_ronghe [main_id, material_id, use_adv] → 消耗融合石 + 材料宠，回 420。
	// 技能领悟：对副宠「主宠没学」的每个技能单独掷骰（境界越高几率越低），
	// 可能领悟 0 个；use_adv=1（高级融合石）保底领悟 1 个。
	reg["rpc_server_summon_ronghe"] = summonC2S{summonHandler: base, op: "rpc_server_summon_ronghe", minArgs: 3, maxArgs: 3, parse: func(args []interface{}) (summonMutate, bool) {
		mainID, ok1 := summonArgID(args, 0)
		materialID, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		useAdv, ok3 := summonArgID(args, 2)
		if !ok3 || useAdv > 1 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, mainID)
			m := summonByID(st, materialID)
			if s == nil || m == nil || materialID == mainID {
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			// 融合前先算出「副宠有、主宠没有」的技能（主宠可领悟的集合）。
			learnable := summonFuseLearnable(s, m)
			if len(learnable) == 0 {
				sendTeamTip(a, hh.Cfg, "副灵兽没有可领悟的技能")
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			// 先扣材料，失败不改档（不删副宠、不加经验）。
			if !paySummonFuseStone(a, hh.Cfg, useAdv > 0) {
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			merged := fs2server.SummonFuseRoll(learnable, useAdv > 0)
			if i := summonIndexOf(st, materialID); i >= 0 {
				fs2server.RemoveSummonAt(st, i)
				s = summonByID(st, mainID) // 删除可能移动了切片下标
			}
			if s == nil {
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			s.Exp += summonRongheExpGain // 待真机调
			s.Grade += summonLianyaoGrade
			s.Lianyao++
			// 技能融合：逐个独立掷骰，结果可能为 0 个；高级融合石保底 1 个。
			// 这是 SkillLib 唯一的增长途径 —— 不做的话所有技能永远 lock=true。
			if len(merged) > 0 {
				s.SkillLib = append(s.SkillLib, merged...)
			}
			fs2server.ApplySummonGrowth(s)
			log.Printf("summon: uid=%d 融合 main=%d material=%d adv=%d 可领悟=%d 实领悟=%v",
				st.UID, mainID, materialID, useAdv, len(learnable), merged)
			hh.reply(a, fnClientSummonRongheRes, []interface{}{stringsToIfaces(merged)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 454 summon_ronghe_shoulong [main_id, 兽笼道具实例 id, use_item] → 420 + 406。
	// 客户端 ronghe_panel 选的是背包里的兽笼道具（第 2 参是道具实例 id，不是副宠），
	// 兽笼携带 1~3 个可传授技能（456/422 下发），融合对每个技能独立掷骰，
	// 并消耗融合石（use_item=1 时改扣高级融合石且保底领悟 1 个）与该兽笼。
	reg["rpc_server_summon_ronghe_shoulong"] = summonC2S{summonHandler: base, op: "rpc_server_summon_ronghe_shoulong", minArgs: 3, maxArgs: 3, parse: func(args []interface{}) (summonMutate, bool) {
		mainID, ok1 := summonArgID(args, 0)
		itemID, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		useAdv, ok3 := summonArgID(args, 2)
		if !ok3 || useAdv > 1 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, mainID)
			if s == nil {
				return
			}
			_, ref, found := bagCurrentRef(st, uint32(itemID))
			cType := ""
			if found {
				cType = ref.CType
			}
			if _, ok := summonpkg.ShoulongItem(cType); !ok {
				log.Printf("summon: uid=%d 兽笼融合失败 item=%d 不是兽笼", st.UID, itemID)
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			learnable := summonFuseLearnableList(s, fs2server.ShoulongSkillList(st, uint32(itemID), cType))
			if len(learnable) == 0 {
				// 与客户端置灰口径一致（check_has_valid_skill=false）：
				// 该兽笼的技能主宠全会，拒绝融合且不消耗道具。
				log.Printf("summon: uid=%d 兽笼融合被拒 main=%d 兽笼=%s 无可学技能", st.UID, mainID, cType)
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			// 先扣融合材料（普通融合石 / 高级融合石），失败不改档。
			if !paySummonFuseStone(a, hh.Cfg, useAdv > 0) {
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			merged := fs2server.SummonFuseRoll(learnable, useAdv > 0)
			if err := ConsumeItemPrefer(a, hh.Cfg, cType, 1, preferToUint(int32(itemID))); err != nil {
				log.Printf("summon: uid=%d 兽笼融合扣道具失败 %s: %v", st.UID, cType, err)
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			delete(st.ShoulongSkills, uint32(itemID))
			if len(merged) > 0 {
				s.SkillLib = append(s.SkillLib, merged...)
				fs2server.ApplySummonGrowth(s)
			}
			log.Printf("summon: uid=%d 兽笼融合 main=%d 兽笼=%s adv=%d 可领悟=%d 实领悟=%v",
				st.UID, mainID, cType, useAdv, len(learnable), merged)
			hh.reply(a, fnClientSummonRongheRes, []interface{}{stringsToIfaces(merged)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 455 summon_shoulong_info [兽笼道具实例 id] → 421 = type_id + grow + struct66。
	// 客户端从物品 tips 的可点击链接发来（addition_func click_id = "is"+instID），
	// 用于预览该兽笼将开出的灵兽；与开笼 466 共用 ShoulongPet 的绑定结果。
	reg["rpc_server_summon_shoulong_info"] = summonC2S{summonHandler: base, op: "rpc_server_summon_shoulong_info", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		itemID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			_, ref, found := bagCurrentRef(st, itemID)
			if found {
				if roll, ok := fs2server.ShoulongPet(st, itemID, ref.CType); ok {
					// 用户口径 2026-12-13（修正）：预览不设境界门槛 —— 点开预览只是想看看
					// 这笼子里是什么宝宝，拦下来会让人以为道具坏了（缘生号点缘生笼也弹
					// 「境界不足」就是典型案例）。门槛只在真正开笼（466）时校验。
					preview := &fs2server.SummonInstance{
						TypeID: roll.TypeID, Skills: roll.Skills,
						SkillLib: roll.SkillLib, TalentSkills: roll.TalentSkills,
					}
					hh.reply(a, fnClientSummonShoulongInfo, []interface{}{
						int32(roll.TypeID), int32(roll.Grow), summonSkillMap(preview),
					})
					return
				}
			}
			// 道具已不存在（丢弃/卖店）或配置缺失：回当前灵兽兜底，避免客户端卡住。
			s := summonOrPrimary(st, itemID)
			hh.reply(a, fnClientSummonShoulongInfo, []interface{}{
				int32(itemID), int32(s.TypeID), summonSkillMap(s),
			})
		}, true
	}}

	// 456 summon_shoulong_skills [兽笼道具实例 id] → 422 = item_id + base 技能数组。
	// 客户端 net/item.lua.dec rpc_client_summon_shoulong_skills 把列表写回
	// item.skill_list（base id），ronghe 面板据此判断该兽笼有没有可学技能。
	reg["rpc_server_summon_shoulong_skills"] = summonC2S{summonHandler: base, op: "rpc_server_summon_shoulong_skills", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		itemID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			_, ref, found := bagCurrentRef(st, uint32(itemID))
			if !found {
				hh.reply(a, fnClientSummonShoulongSkills, []interface{}{int32(itemID), []interface{}{}})
				return
			}
			list := fs2server.ShoulongSkillList(st, uint32(itemID), ref.CType)
			hh.reply(a, fnClientSummonShoulongSkills, []interface{}{int32(itemID), stringsToIfaces(list)})
		}, true
	}}

	// 457 summon_skills [summon_id] → 423 summon_skills = id + struct66。
	reg["rpc_server_summon_skills"] = summonC2S{summonHandler: base, op: "rpc_server_summon_skills", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
		}, true
	}}

	// 458 summon_start_super_lianyao [summon_id] → 426 = id + struct65。
	reg["rpc_server_summon_start_super_lianyao"] = summonC2S{summonHandler: base, op: "rpc_server_summon_start_super_lianyao", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonVSuperLianyaoTalent, []interface{}{
				int32(id), summonTalentMap(s),
			})
		}, true
	}}

	// 459 summon_super_lianyao [summon_id, lock_set] → 高级炼妖：扣炼妖石 30 个，
	// 已达上限的属性保持原值（自动锁定），玩家手动锁定的项同样保持原值，
	// 其余项重随，回 426（v_super_lianyao_talent）预览包。
	//
	// 第二个参数是客户端手动锁定的**属性名数组**（`lock_set`，元素如 iZZSpeed，
	// 取自 panel2/summon/summon_lianyao_ex_panel.lua.dec:311-368 的 real_prop）。
	// 旧实现丢弃该参数，玩家花炼妖值解锁的锁定形同虚设。
	reg["rpc_server_summon_super_lianyao"] = summonC2S{summonHandler: base, op: "rpc_server_summon_super_lianyao", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		lockList, okList := summonStrictStringList(args, 1, true, 32, 64)
		if !okList {
			return nil, false
		}
		locked := make(map[string]bool)
		for _, name := range lockList {
			if name != "" {
				locked[name] = true
			}
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if err := ConsumeItem(a, hh.Cfg, summonItemLianyao, summonSuperCost); err != nil {
					itemUseTip(a, hh.Cfg, "炼妖石不足，无法高级炼妖。")
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
					return
				}
				// 同 443：只算不落库，460 确认时才写回；基准取同宠草稿。
				base := summonTalentBase(st, s)
				draft := fs2server.RollSummonTalentDraft(&base, true, locked)
				// 排查日志（2026-12-12）：确认客户端 lock_set 是否真的到达、
				// 以及锁定项有没有被重随。基准值（base）是面板当前显示值。
				log.Printf("summon: uid=%d 高级炼妖 id=%d 锁定=%d 项=%v 基准敏=%d 新敏=%d 基准HP=%d 新HP=%d",
					st.UID, id, len(locked), locked,
					base.ZzSpe, draft.ZzSpe, base.ZzHP, draft.ZzHP)
				fs2server.SetSummonTalentDraft(st, draft)
				s.Lianyao += summonSuperCost
				// 高级炼妖一次消耗 30 个炼妖石，活动面板按 30 次计（用户 2026-12-12 口径）。
				fs2server.ActivityProgress(st, fs2server.ActivitySummonLianyao, summonSuperCost)
				// 回 426（v_super_lianyao_talent）：客户端写 iZZ*_tmp 并执行
				// on_finish_lianyao 刷新对比面板（net/summon.lua:812）。
				preview := draft.Preview(s)
				hh.reply(a, fnClientSummonVSuperLianyaoTalent, []interface{}{int32(id), summonTalentMap(&preview)})
				return
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 460 summon_super_talent_confirm [summon_id, session] → 回 425 + 406。
	//
	// 459 只算出了草稿；确认面板点「替换」时才把草稿写回实例：
	//   425 rpc_client_summon_talent  → 把 iZZ*/iInit* 正式字段写成新值；
	//   406 rpc_client_summon_info    → 刷新 att/spe/def/maxhp 等派生属性。
	// 旧实现回 426（tmp 包），正式字段永远不会更新，表现为"替换不生效"。
	reg["rpc_server_summon_super_talent_confirm"] = summonC2S{summonHandler: base, op: "rpc_server_summon_super_talent_confirm", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			applySummonTalentDraft(st, id)
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonTalent, []interface{}{int32(id), summonTalentMap(s)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 461 summon_swap [id1, id2]（实例 id，不是栏位）→ 交换 Pos，回两帧 406。
	reg["rpc_server_summon_swap"] = summonC2S{summonHandler: base, op: "rpc_server_summon_swap", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id1, ok1 := summonArgID(args, 0)
		id2, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 || id1 == 0 || id2 == 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			i, j := summonIndexOf(st, id1), summonIndexOf(st, id2)
			if i >= 0 && j >= 0 {
				st.Summons[i].Pos, st.Summons[j].Pos = st.Summons[j].Pos, st.Summons[i].Pos
			}
			// 两端都要刷新，客户端按实例缓存整张 summon_t；
			// 缺失的实例回空快照，避免面板停在等待应答。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id1)))
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id2)))
		}, true
	}}
}
