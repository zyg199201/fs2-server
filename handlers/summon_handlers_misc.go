package handlers

// summon_handlers_misc.go —— 召唤兽其余处理器注册（自 summon.go 的 RegisterSummonHandlers 拆出，语义不变）。

import (
	"log"

	"fs2server"
)

func registerSummonMiscHandlerSet(reg map[string]Handler, base summonHandler) {
	// 462 summon_talent [summon_id] → 425 = id + struct65。
	reg["rpc_server_summon_talent"] = summonC2S{summonHandler: base, op: "rpc_server_summon_talent", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonTalent, []interface{}{int32(id), summonTalentMap(s)})
		}, true
	}}

	// 463 summon_talent_confirm [summon_id, session] → 回 425 + 406。
	//
	// 443 只算出了草稿；确认面板点「替换」时把草稿写回实例：
	//   425 → 写正式资质字段（iZZ*/iInit*）；
	//   406 → 刷新派生属性（att/spe/def/maxhp）。
	reg["rpc_server_summon_talent_confirm"] = summonC2S{summonHandler: base, op: "rpc_server_summon_talent_confirm", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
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

	// 464 summon_wield_skill [summon_id, action, skill_name, slot] → 回 423。
	//
	// 这是**灵兽技能面板**的协议，与人物技能/装备栏无关：协议名里的 wield 指
	// 「把技能装进灵兽的已激活栏（Skills，最多 5 格）」，UI 上就是「激活」与
	// 「取消激活」两个动作。封神2（is_fengshen2）实际加载的是
	// panel2/summon/summon_skill_panel_tmp.lua，四个调用点：
	//   :459  激活按钮     → (id, 1, base_id, 0)
	//   :550  取消激活     → (id, 0, base_id, 0)   ← 2026-12-08 用户报的正是这条
	//   :1149 变更面板取消 → (id, 0, base_id, 0)
	//   :1225 拖拽到指定栏 → (id, 1, base_id, idx)
	// 花 88 元宝领悟走的是另一条协议 465 yuanbao_active_skill（:520）。
	//
	// action: 0=取消激活，1=激活（装备进栏）；slot: 0=自动选空位，>0=指定栏位。
	// 旧实现把第 2 个参数当栏位，导致拖拽永远只写 Skills[1]、
	// 取消激活反而把技能装到 Skills[0]。
	//
	// 三个分支（装备/取消激活/拖拽）客户端传的都是 **base_id**（面板自己
	// 砍位得到的），而 Skills/SkillLib 存的是完整 id：所有匹配必须走
	// skillBaseMatch 归一（indexOfSkillBase / clearSkillSlotsByBase），
	// 任何一处用精确相等就会静默失效（2026-12-08「无法取消激活」即此）。
	reg["rpc_server_summon_wield_skill"] = summonC2S{summonHandler: base, op: "rpc_server_summon_wield_skill", minArgs: 4, maxArgs: 4, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		action, ok2 := argInt32(args, 1)
		name, ok3 := summonArgString(args, 2)
		slot, ok4 := argInt32(args, 3)
		if !ok1 || !ok2 || !ok3 || !ok4 || slot < 0 ||
			(action != 0 && action != 1) || name == "" || len(name) > 64 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				hh.reply(a, fnClientSummonSkills, []interface{}{
					int32(id), summonSkillMap(summonOrPrimary(st, id)),
				})
				return
			}
			if action == 0 {
				// 取消激活：清空该技能占用的栏位。
				//
				// 客户端 unactive_skill（summon_skill_panel.lua:550）发的是
				// skill_info.base_id（如 "618"），而 Skills 存的是技能库里的**完整 id**
				// （如 "6183"）——旧实现 `v == name` 精确相等永远匹配不上，取消激活
				// 静默失败：日志照打「取消成功」，客户端重刷面板技能还在
				// （2026-12-08 用户报告「无法取消激活技能」）。
				// 与上面的装备路径同口径：按 base 归一匹配。
				cleared := clearSkillSlotsByBase(s.Skills, name)
				s.Skills = trimTrailingEmptySkills(s.Skills)
				if cleared == 0 {
					log.Printf("summon: uid=%d 取消激活未命中任何栏位 base=%s id=%d skills=%v",
						st.UID, name, id, s.Skills)
				} else {
					log.Printf("summon: uid=%d 取消激活技能 base=%s id=%d 清空栏位=%d", st.UID, name, id, cleared)
				}
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				if cleared > 0 {
					// 同上：状态真的变了才补 406，让属性区与实力值当场刷新。
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
				}
				return
			}
			// 装备（"激活"按钮，免费）必须校验**已融合学会**：
			// 客户端 summon_skill_panel_3.lua.dec:441-451 在发 464 前已挡掉
			// lock==true 的技能，服务端不能无条件信任客户端 ——
			// 旧实现直接写 Skills[slot]，等于免费装备任意技能。
			libIdx := indexOfSkillBase(s.SkillLib, name)
			if libIdx < 0 {
				log.Printf("summon: uid=%d 装备技能被拒（未学会 %s）id=%d", st.UID, name, id)
				sendTeamTip(a, hh.Cfg, "您的灵兽还未融合学会该技能")
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				return
			}
			// 先归一到库内的 base（SkillLib 存 base），再按灵兽境界取完整 id：
			// tSkillList 不拼 "1"，客户端直接 string.sub(id,1,-2) 砍位反查，
			// 写入 base 会被砍成"61"（张冠李戴）或""（查不到）。
			// 取档失败时同样回退写库内原值，不阻断装备。
			full, ok := fs2server.SummonSkillFullIDAt(s.SkillLib[libIdx], summonJingjieOf(s))
			if !ok {
				log.Printf("summon: uid=%d 装备取档失败 base=%s 境界=%d，回退写库内原值 id=%d",
					st.UID, s.SkillLib[libIdx], summonJingjieOf(s), id)
				full = s.SkillLib[libIdx]
			}
			name = full
			// 孔位基准换算（**别再直接拿 slot 当下标**）：
			//
			// 客户端 summon_skill_panel.lua:1013 `skill_wnd.idx = i`，i 走 1..10，
			// 拖拽时把这个 1-based 孔位号原样发上来（:1225 `... , 1, base_id, idx`）；
			// 而 Skills 是 Go 切片，下发后 Lua 侧同样 1-based，于是
			//
			//	孔位 i  ↔  Go s.Skills[i-1]
			//
			// 旧实现 `target := int(slot)` 整体错一格：拖到孔位 1（缘生）会写进
			// Skills[1]，客户端就画在孔位 2 上 —— 2026-12-08 用户报告
			// 「拖到缘生孔，技能却落到别的境界孔位」。
			// 同一处基准错位也污染了上面的重复装备判定，改为比较换算后的下标。
			//
			// 孔位解锁校验（2026-12-12）：客户端按 pos_to_jingjie / pos_to_grow
			// 给每个孔位画遮罩，服务端必须同口径拦截——否则改包就能把技能塞进
			// 未解锁的高境界孔位。slot 是 1-based 孔位号。
			if slot > 0 && !fs2server.SummonSkillSlotUnlocked(s, int(slot)) {
				log.Printf("summon: uid=%d 装备技能被拒（孔位 %d 未解锁）id=%d 境界=%d grow=%d",
					st.UID, slot, id, s.Jingjie, s.Grow)
				sendTeamTip(a, hh.Cfg, "该技能孔位尚未解锁")
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				return
			}
			// 技能境界不得超过孔位要求（2026-12-13）：
			// 客户端拖拽前按 skill_info.skill_jingjie <= skill_wnd.jingjie 置灰
			// （summon_skill_panel.lua.dec:1195-1219），服务端必须同口径拦截，
			// 否则改包能把灵虚技能塞进缘生孔位、绕开境界成长。
			if slot > 0 {
				if need, okNeed := fs2server.SummonSkillSlotJingjie(int(slot)); okNeed {
					if jj, okJJ := fs2server.SummonSkillJingjie(s.SkillLib[libIdx]); okJJ && jj > need {
						log.Printf("summon: uid=%d 装备技能被拒（技能境界 %d > 孔位 %d 要求 %d）id=%d",
							st.UID, jj, slot, need, id)
						sendTeamTip(a, hh.Cfg, "该技能境界高于孔位要求")
						hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
						return
					}
				}
			}
			target := slotIndexFromClient(slot)
			if exist := indexOfSkillBase(s.Skills, name); exist >= 0 && (target < 0 || exist != target) {
				sendTeamTip(a, hh.Cfg, "该技能已经装备在其他栏位")
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				return
			}
			if target < 0 {
				// 未指定栏位（替换按钮 :459、465 元宝激活）：在**已解锁**的孔位里
				// 找第一个空位；都满了再拒绝，避免落到未解锁孔位上。
				for i := 0; i < fs2server.SummonSkillSlotCount; i++ {
					if !fs2server.SummonSkillSlotUnlocked(s, i+1) {
						continue
					}
					if i >= len(s.Skills) || s.Skills[i] == "" {
						target = i
						break
					}
				}
				if target < 0 {
					// 2026-12-14：满栏位时客户端会改走"选孔替换"（点技能 → 点目标孔位），
					// 这里只会被旧客户端/异常时序打到，提示改成可操作的引导，
					// 不再只回一句"孔位已满"让人以为技能换不掉。
					sendTeamTip(a, hh.Cfg, "灵兽技能栏已满，请选择要替换的技能孔位")
					hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
					return
				}
			}
			for len(s.Skills) <= target {
				s.Skills = append(s.Skills, "")
			}
			// name 已在上方归一为技能库里的实际值（完整 id，含等级档），
			// 与 465 激活写入、卸下匹配同一口径。
			s.Skills[target] = name
			// 裁掉尾部空栏位：反复拖拽/取消会留下成串空串，Skills 越积越长；
			// 尾部空串对客户端无信息量（skill_list[i] 为空即渲染「未开启」）。
			s.Skills = trimTrailingEmptySkills(s.Skills)
			log.Printf("summon: uid=%d 装备技能 %s slot=%d→下标%d id=%d", st.UID, name, slot, target, id)
			hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
			// 装备成功同样要刷属性区/实力（否则拖上技能后数值不动）。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 465 summon_yuanbao_active_skill [summon_id, skill_name] → 加技能库，回 423。
	// 元宝消耗单价没有配置依据，先不扣元宝（待真机调）。
	// 465 summon_yuanbao_active_skill [summon_id, base_id, 0] → 423 summon_skills。
	//
	// 原版权威规则（panel/summon/summon_skill_panel_3.lua.dec:489-536）：
	//   - 技能 lock==true = 灵兽**还没融合学会**，客户端直接拦下不让点；
	//   - lock==false（已在 SkillLib）= 可以花 88 元宝「领悟」；
	//   - 已激活再点 = 取消激活（不返还元宝）。
	// 旧实现把传入的名字直接 append 进 SkillLib，等于花 0 元宝凭空学会任意技能。
	reg["rpc_server_summon_yuanbao_active_skill"] = summonC2S{summonHandler: base, op: "rpc_server_summon_yuanbao_active_skill", minArgs: 2, maxArgs: 2, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		baseID, ok2 := summonArgString(args, 1)
		if !ok1 || !ok2 || baseID == "" || len(baseID) > 64 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.handleActiveSkill(a, id, baseID)
		}, true
	}}

	// 466 use_shoulong [item_id]：打开兽笼 → 随机获得一只同种族灵兽。
	reg["rpc_server_use_shoulong"] = summonC2S{summonHandler: base, op: "rpc_server_use_shoulong", minArgs: 1, maxArgs: 1, parse: func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			openShoulong(st, a, hh, int32(id))
		}, true
	}}
}
