package fs2server

// summon_switch.go —— 战斗内换宠（用户口径：宠物死亡或未死亡都可以换）。
//
// 客户端权威契约（_offline/exported/game/fight/ui/fight_summon_wnd.lua.dec:31）：
//
//	server_fight_cmd(fight:get_cur_operator_id(), CMD_SUMMON, summon_id, 0, 0)
//
// 即 325 上行 cmd="summon"、op_id=**英雄 fighter_id**、skill_id=**灵兽实例 id**。
// 召唤面板的候选项默认是英雄全部宠物（fight_info.lua.dec:789-807
// get_summon_prop_list，按 iPos 排序），服务端用下行命令
// **92「不可召唤列表」**（FIGHT_CMD_ID[92]，fight_protocol.lua.dec:788-803）
// 把当前不可召唤的实例 id 剔除。
//
// 因此本文件负责三件事：
//  1. 收到召唤指令 → 撤下原出战宠（82 死亡离场）→ 新宠继承同一站位上场（40）；
//  2. 每次战场宠物集合变化后重发 92，让客户端面板只列出"真正可召唤"的宠；
//  3. 与 375/385 同仇敌忾共用 registerSummonUnit / freeSummonOrder，避免漂移。
//
// 修复的历史缺陷：
//   - summonHandler 要求 op 是灵兽，玩家(英雄)发的召唤被当异常输入拒绝，
//     日志「summon 施法者 X 不是已登记灵兽单位」——换宠 100% 失效；
//   - 432 set_summon_fight 只改存档字段 FightSummonID，战斗中无任何消费者；
//   - 战死宠物继续占 Ctx.positions，替补只能排后排且点原格子打到 0 血单位。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	"log"
	"sort"
	"strconv"
	"strings"
)

// summonSwitchOrderBase 我方灵兽默认站位（fightSummonOrder=3）。仅在「原出战宠
// 没有可继承站位」且 ctx 未就绪时用于兜底选位；正常换宠继承原宠 order（用户口径）。
const summonSwitchOrderBase = int32(3)

// playerSummonSwitch 处理玩家发出的「换宠」指令（cmd="summon"、op=英雄）。
//
// 方案 A（用户拍板）：换上场 = 撤下原出战宠 + 新宠继承同一站位。
// 因此场上我方宠物恒为 1 只，不破坏 66 单槽位/敌方 AI/66 操作列表的既有假设。
// 换宠消耗该英雄本回合行动（客户端点选后即 fire_event("skill_finish")）。
func (svc *SummonService) playerSummonSwitch(sess *session, cmd FightCmd, tables *fightpkg.FightTables) {
	if svc.Server == nil || sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	if fs.Ctx == nil {
		return
	}
	p := fs.playerOfFID(cmd.OpID)
	if p == nil || p.St == nil {
		log.Printf("fight: 换宠指令 op=%d 不是参战英雄，忽略", cmd.OpID)
		return
	}
	st := p.St
	if len(st.Summons) == 0 {
		log.Printf("fight: uid=%d 换宠失败——没有任何灵兽", p.UID)
		return
	}
	// skill 字段是灵兽实例 id（客户端必传）。空/"0" 视为取消换宠（空过一回合）。
	want, err := strconv.ParseUint(cmd.SkillID, 10, 32)
	if err != nil || want == 0 {
		log.Printf("fight: uid=%d 换宠参数 %q 非法，按空过处理", p.UID, cmd.SkillID)
		return
	}
	pick := summonByIDInState(st, uint32(want))
	if pick == nil {
		log.Printf("fight: uid=%d 换宠失败——实例 %d 不在灵兽列表", p.UID, want)
		return
	}
	if pick.HP <= 0 {
		log.Printf("fight: uid=%d 换宠失败——灵兽 %d 已战死", p.UID, want)
		return
	}
	// 点到自己（已在场的那只）：无需换，空过一回合。
	if _, onField := fs.Ctx.UnitOf(int32(pick.SummonID)); onField {
		log.Printf("fight: uid=%d 灵兽 %d 已在场，本次换宠空过", p.UID, want)
		return
	}
	// 原出战宠：优先用 Ctx 里真实登记的、属于本玩家的灵兽（比 FightSummonID 准，
	// 因为中途换宠/复活会让两者短暂不一致）。**包含已战死的那只**——它的站位
	// 就是"原宠站位"，必须由新宠继承（用户口径）。
	incumbent := summonSwitchIncumbent(fs, p)
	order := summonSwitchOrder(fs, incumbent)
	// 已战死且早已倒地的不需要再发 82（客户端已按 50,die 离场）；只有还活着的
	// 才需要显式 82 撤场。
	outgoing := int32(0)
	if incumbent != 0 {
		if hp, _, ok := fs.Ctx.HPInfoOf(incumbent); ok && hp > 0 {
			outgoing = incumbent
		} else {
			// 死了但仍占 Ctx：只摘登记，不发 82。
			fs.unregisterSummonUnit(p, incumbent)
		}
	}
	if !svc.summonSwapField(sess, p, pick, outgoing, order, tables) {
		return
	}
	// 出战指针是「战前选择」的持久化值，战斗中**不改写**（2026-12-08 用户口径）：
	// 战斗结束回城后仍应是开战前选的那只，而不是这次换上去的。场上实际是谁
	// 只由 Ctx / FightPlayer.SummonFIDs 决定，本字段在战斗内没有任何消费者。
	log.Printf("fight: uid=%d 换宠 %d→%d order=%d（出战指针保持 %d）",
		p.UID, incumbent, pick.SummonID, order, st.FightSummonID)
}

// summonSwitchIncumbent 找到该玩家"当前占着出战位"的灵兽 fighter_id（0=无）。
//
// 包含**已战死但仍在 Ctx 里**的那只——因为用户口径是「新宠与原宠保持同一站位」，
// 战死宠即使已经倒地，它的站位仍是"原宠站位"，必须被新宠继承（否则换上来的
// 宠会被挤到后排）。是否给它发 82 由调用方按存活与否决定。
func summonSwitchIncumbent(fs *BattleState, p *FightPlayer) int32 {
	if fs == nil || fs.Ctx == nil || p == nil {
		return 0
	}
	cands := make([]int32, 0, len(p.SummonFIDs))
	for _, fid := range p.SummonFIDs {
		if _, ok := fs.Ctx.UnitOf(fid); !ok {
			continue
		}
		if owner, ok := fs.OpOwner[fid]; ok && owner != p.UID {
			continue
		}
		cands = append(cands, fid)
	}
	if len(cands) == 0 {
		return 0
	}
	// 优先活着的；都死了才退回死亡宠（继承其站位）。
	sort.Slice(cands, func(i, j int) bool { return cands[i] < cands[j] })
	for _, fid := range cands {
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp > 0 {
			return fid
		}
	}
	return cands[0]
}

// summonSwitchOrder 新宠站位（用户口径：与原宠保持同一站位）。
// 原宠有登记站位时直接继承；没有（首只宠物/异常存档）才走空闲位兜底。
func summonSwitchOrder(fs *BattleState, outgoing int32) int32 {
	if fs != nil && fs.Ctx != nil && outgoing != 0 {
		if pos, ok := fs.Ctx.positions[outgoing]; ok {
			return pos.order
		}
	}
	return freeSummonOrder(fs.Ctx)
}

// summonSwapField 换宠落库+发包：
//
//	组 1：82 原宠死亡离场（客户端 quit_list，回收其模型/血条）
//	组 2：40 新宠入场（我方 force=1，继承原宠 order）
//	组 3：15 新宠血蓝（必须晚于 40，否则客户端还不认识这个单位）
//
// 分三个动作组的原因：builder 组内铺序固定为 15 先于 40，同组会让血条帧
// 先于建单位到达而被客户端丢弃（死亡分裂 spawnSplits 踩过同一个坑）。
func (svc *SummonService) summonSwapField(sess *session, p *FightPlayer, pick *SummonInstance, outgoing, order int32, tables *fightpkg.FightTables) bool {
	if svc.Server == nil || sess == nil || p == nil || pick == nil {
		return false
	}
	fs := sess.getBattle()
	if fs == nil || fs.Ctx == nil {
		return false
	}
	// 0) 把被换下的宠物从本回合操作者队列里剔除。
	// 关键：换宠是"英雄"的动作，被撤下的宠物不该再等它的 325——否则回合要
	// 卡到 30s 超时兜底才结算（真机表现为"换宠后整队僵住"）。
	if outgoing != 0 {
		fs.dropTurnOperator(outgoing)
	}
	// 1) 先摘掉原宠的 Ctx 登记（站位让给新宠；82 由组 1 下发）。
	if outgoing != 0 {
		fs.unregisterSummonUnit(p, outgoing)
	}
	// 2) 新宠按开战同一口径登记（查表层/归属/SummonFIDs/等级/被动/触发/属性）。
	registerSummonUnit(fs, p, pick, order)

	fid := int32(pick.SummonID)
	hp, maxHP, okHP := fs.HPInfo(fid)
	mp, maxMP, _ := fs.MPInfo(fid)
	pct := int32(100)
	if okHP && maxHP > 0 {
		pct = battlePct(hp, maxHP)
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	mpPct := int32(100)
	if maxMP > 0 {
		mpPct = battlePct(mp, maxMP)
	}
	if mpPct < 0 {
		mpPct = 0
	}
	if mpPct > 100 {
		mpPct = 100
	}
	name := pick.Name
	if name == "" {
		name = strconv.FormatUint(uint64(pick.TypeID), 10)
	}
	groups := make([]ActionGroup, 0, 3)
	if outgoing != 0 {
		groups = append(groups, ActionGroup{Quits: []int32{outgoing}})
	}
	groups = append(groups,
		ActionGroup{AddFighters: []FighterRow{{
			FighterID: fid, Name: name, Force: 1, Order: order, ShapeID: int32(pick.Resid),
		}}},
		ActionGroup{Percents: []PercentRow{
			{Target: fid, Prop: "iHpMax", Value: maxHP},
			{Target: fid, Prop: "iHp", Value: hp},
			{Target: fid, Prop: "iHpPercent", Value: pct},
			{Target: fid, Prop: "iMpMax", Value: maxMP},
			{Target: fid, Prop: "iMp", Value: mp},
			{Target: fid, Prop: "iMpPercent", Value: mpPct},
		}},
	)
	plan := &CastPlan{CasterID: int32(p.UID), SkillID: tickShellSkillID, Tick: true, Groups: groups}
	if !svc.Fight().castPlan(sess, plan, tables) {
		// 组流失败：回滚，保证双端认知不分叉（原宠重新登记回去）。
		fs.unregisterSummonUnit(p, fid)
		if outgoing != 0 {
			if old := summonByIDInState(p.St, uint32(outgoing)); old != nil {
				registerSummonUnit(fs, p, old, order)
			}
		}
		return false
	}
	// 3) 面板与操作列表：67/70 给 owner，66 按人个性化重发。
	svc.Fight().sendBattleTo(fs, p.UID, buildFightMsgString(fmt.Sprintf("67,%d,%s", fid, summonSkillIDList(pick)), false))
	svc.Fight().sendBattleTo(fs, p.UID, buildFightMsgString(fmt.Sprintf("70,%d,attack,skill,defense,hold", fid), false))
	for _, playerUID := range fs.playerUIDs() {
		svc.Fight().sendBattleTo(fs, playerUID,
			buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
	}
	// 4) 92 不可召唤列表：换完之后原宠已在场（不可再召唤），新宠同理。
	svc.sendSummonForbidden(fs, 0)
	return true
}

// dropTurnOperator 从本回合待收集操作者队列中移除一个 fighter_id，
// 并清掉它已缓存的指令（若已交过）。换宠/替补撤场后必须调用，否则该宠物
// 永远等不到 325，回合只能靠超时兜底推进。
func (fs *BattleState) dropTurnOperator(fid int32) {
	if fs == nil || fid == 0 {
		return
	}
	fs.TurnMu.Lock()
	defer fs.TurnMu.Unlock()
	if fs.TurnOps != nil {
		kept := fs.TurnOps[:0]
		for _, op := range fs.TurnOps {
			if op != fid {
				kept = append(kept, op)
			}
		}
		fs.TurnOps = kept
	}
	if fs.TurnCmds != nil {
		delete(fs.TurnCmds, fid)
	}
}

// sendSummonForbidden 下发 92「不可召唤列表」：把当前**不能召唤**的灵兽实例 id
// 告诉客户端，面板据此剔除（fight_protocol.lua.dec:788-803）。
//
// 不可召唤 = 已在场（含刚上场的新宠与尚未离场的旧宠）+ 已战死。
// 不下发这条命令时，客户端面板会列出英雄全部宠物，玩家可以反复"召唤"同一只，
// 服务端只能空过，表现为点击无反应（真机已实证）。
func (svc *SummonService) sendSummonForbidden(fs *BattleState, only uint32) {
	if svc.Server == nil || fs == nil || fs.Ctx == nil {
		return
	}
	for _, uid := range fs.playerUIDs() {
		if only != 0 && uid != only {
			continue
		}
		p := fs.playerOfUID(uid)
		if p == nil || p.St == nil {
			continue
		}
		forbidden := make([]string, 0, len(p.St.Summons)+len(p.SummonFIDs))
		seen := map[uint32]bool{}
		// 已在场的（含中途替补）
		for _, fid := range p.SummonFIDs {
			if fid <= 0 {
				continue
			}
			if _, ok := fs.Ctx.UnitOf(fid); !ok {
				continue
			}
			if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
				continue // 战死的由下面的血量判据统一处理
			}
			if seen[uint32(fid)] {
				continue
			}
			seen[uint32(fid)] = true
			forbidden = append(forbidden, strconv.FormatInt(int64(fid), 10))
		}
		// 已战死的
		for i := range p.St.Summons {
			su := &p.St.Summons[i]
			if su.HP > 0 {
				continue
			}
			if seen[su.SummonID] {
				continue
			}
			seen[su.SummonID] = true
			forbidden = append(forbidden, strconv.FormatUint(uint64(su.SummonID), 10))
		}
		msg := "92"
		if len(forbidden) > 0 {
			msg += "," + joinStrings(forbidden, ",")
		}
		svc.Fight().sendBattleTo(fs, uid, buildFightMsgString(msg, false))
	}
}

// joinStrings 极简拼接（避免为一次调用引入 strings.Join 的额外 import 语义混淆）。
func joinStrings(items []string, sep string) string {
	out := ""
	for i, it := range items {
		if i > 0 {
			out += sep
		}
		out += it
	}
	return out
}

// summonByIDInState 在指定玩家存档里按实例 id 找灵兽实例。
func summonByIDInState(st *PlayerState, id uint32) *SummonInstance {
	if st == nil || id == 0 {
		return nil
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == id {
			return &st.Summons[i]
		}
	}
	return nil
}

// freeSummonOrder 给我方（force=1）灵兽找空闲站位：按槽位表的宠列
// （1P..5P = 3/2/4/1/5，即各头像位正前方一格）找第一个空位；1..10 全占满时
// 退到"我方最大 order+1"（第三排，至少不与英雄/灵兽同格）。
// 只在「原宠无站位可继承」时兜底使用。
func freeSummonOrder(ctx *TurnCtx) int32 {
	if ctx == nil {
		return summonSwitchOrderBase
	}
	used := map[int32]bool{}
	maxOrder := int32(0)
	for _, p := range ctx.positions {
		if p.force != 1 {
			continue
		}
		used[p.order] = true
		if p.order > maxOrder {
			maxOrder = p.order
		}
	}
	for _, slot := range fightSlotTable {
		if o := fightSlotSummonOrder(slot); !used[o] {
			return o
		}
	}
	return maxOrder + 1
}

// registerSummonUnit 把一只灵兽登记成本场战斗单位（开战 / 换宠 / 同仇敌忾共用）：
// 查表层、归属表、SummonFIDs、Ctx 单位/站位、等级、被动、触发、stat_mod。
func registerSummonUnit(fs *BattleState, p *FightPlayer, su *SummonInstance, order int32) {
	if fs == nil || fs.Ctx == nil || p == nil || su == nil {
		return
	}
	fid := int32(su.SummonID)
	if fs.Summons == nil {
		fs.Summons = map[int32]*SummonInstance{}
	}
	fs.Summons[fid] = su
	if fs.OpOwner == nil {
		fs.OpOwner = map[int32]uint32{}
	}
	fs.OpOwner[fid] = p.UID
	if !fidInList(p.SummonFIDs, fid) {
		p.SummonFIDs = append(p.SummonFIDs, fid)
	}
	fs.Ctx.RegisterAt(fid, UnitSummon, 1, order)
	fs.Ctx.SetSummonGrade(fid, int32(su.Grade))
	// 生效源 = 已激活技能 + 天生技（SummonEffectiveSkills）。
	// 用户口径 2026-12-08：「下方技能孔位内激活才是真的生效」——SkillLib/TalentSkills
	// 不参与战斗。但**天生技是例外**（2026-12-14 口径）：种族技能栏里的出生技
	// （6111/3121/4611/1641/7611 与神兽版 9501/9201/9301/9401/9601）常驻生效、
	// **不占技能孔位**，所以由 SummonEffectiveSkills 无条件并入，不走孔位。
	raw := SummonEffectiveSkills(su)
	registerSummonPassives(fs.Ctx, fid, raw)
	registerSummonTriggers(fs.Ctx, fid, raw)
	registerSummonStatMods(fs, fid, su, raw)
	// 灵兽入场**保持存档血量**，不按叠加上限回满 —— 与面板（406 summon_t）同源：
	// 「上限涨了但当前血量不动（激活技能/内丹不回血）」（summon_payload.go 注释）。
	// 因此带 iHpMax 被动（上限 10000→42106）的灵兽入场即 24% 血条，
	// 面板同样显示 24%，两者一致，不是错位。
}

// unregisterSummonUnit 撤销一次上场登记（换宠撤旧宠 / 组流失败回滚）。
// 只摘 Ctx 单位表与站位 + SummonFIDs，不动实例血量（收场统一回满）。
func (fs *BattleState) unregisterSummonUnit(p *FightPlayer, fid int32) {
	if fs == nil || fs.Ctx == nil || fid == 0 {
		return
	}
	delete(fs.Summons, fid)
	delete(fs.OpOwner, fid)
	delete(fs.Ctx.units, fid)
	delete(fs.Ctx.positions, fid)
	if p != nil {
		kept := p.SummonFIDs[:0]
		for _, id := range p.SummonFIDs {
			if id != fid {
				kept = append(kept, id)
			}
		}
		p.SummonFIDs = kept
	}
}

// summonSkillIDList 把灵兽 Skills（字符串原始 id）拼成 67 帧的技能列。
//
// 过滤口径必须与开战 sendPanel67 **完全一致**（filterSummonSkillIDs：剔纯被动 +
// 纯触发技）。旧实现只做「能解析成正整数就发」，换宠/召唤重发 67 时被动会重新
// 出现在技能面板（开战那条过滤被绕过），玩家点下去服务端只能按防御兜底。
// 解析失败的短 id / 空串照旧跳过（0 与非数字不发）。
func summonSkillIDList(su *SummonInstance) string {
	if su == nil {
		return ""
	}
	ids := make([]uint32, 0, len(su.Skills))
	for _, raw := range su.Skills {
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || v == 0 {
			continue
		}
		ids = append(ids, uint32(v))
	}
	ids = filterSummonSkillIDs(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.FormatUint(uint64(id), 10))
	}
	return strings.Join(parts, ",")
}
