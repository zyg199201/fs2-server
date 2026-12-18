package handlers

// skill_learn.go —— 角色技能学习入口 rpc_server_learn_skill（fid 645）。
//
// 客户端 `panel/skill/skill_main_panel.lua.dec:314` 点击"学习"时调用：
//
//	rpc_server_learn_skill(ctx, next_learn_id, learn_flag)
//
// rpc.cfg 645 的 ArgList = [ctx, array, string, int] → 上线 values = (skill_id, flag)。
// 旧服务端没有注册 645，点击学习没有任何反应（2026-12-11 用户反馈）。
//
// 学习语义：
//   - skill_id 是完整技能 id（如 6452 = 秘法2级）；
//   - 同一 base（去掉末位等级）的旧等级要被替换，不能同时存在；
//   - **服务端校验**等级门槛、职业系，并按 learn_flag 扣金钱/元宝
//     （费用表来自客户端 info_skill_config，见 fs2server/skill_learn_cost.go）；
//   - 成功后回 493（删旧）+ 490（加新）+ 497（全量技能列表）刷新面板。

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"log"
	"strconv"

	"fs2server"
	"fs2server/internal/protocol"
)

const fnServerLearnSkill = "rpc_server_learn_skill"

// SkillLearn 处理 rpc_server_learn_skill(645)。
type SkillLearn struct{ Cfg *proto.RpcConfig }

func (h SkillLearn) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerLearnSkill, args, 2, 2) {
		return
	}
	sid, ok := guardString(a, fnServerLearnSkill, args, 0, 32, false)
	if !ok {
		return
	}
	n, err := strconv.ParseUint(sid, 10, 32)
	if err != nil || n == 0 {
		reject(a, fnServerLearnSkill, "invalid skill id")
		return
	}
	// learn_flag：0 = 用金钱学，1 = 用元宝学（客户端 skill_main_panel.lua:309-350）。
	learnFlag, ok := guardInt32(a, fnServerLearnSkill, args, 1, 0, 1)
	if !ok {
		return
	}
	st := a.State
	newID := strconv.FormatUint(n, 10)

	// ---- 服务端校验与扣费 ----
	//
	// 客户端只负责显示花费并弹确认框（skill_main_panel.lua:319-350），真正的
	// 等级门槛与扣减必须在这里做，否则学技能等于免费（2026-12-12 复核发现）。
	cost, ok := fs2server.SkillLearnCostOf(newID)
	if !ok {
		// 未知技能 / 召唤兽技能（灵兽技能走 465 元宝领悟），一律拒绝。
		sendTeamTip(a, h.Cfg, "该技能无法学习")
		return
	}
	if cost.Req > 0 && int(st.Level) < cost.Req {
		sendTeamTip(a, h.Cfg, fmt.Sprintf("需要角色达到 %d 级才能学习该技能", cost.Req))
		return
	}
	// 职业系校验：只能学**本门派三系**（致命/执言/问强…）的技能。
	// 注意不能拿"当前装备系"来卡：三系共用一份 Skills 表，切装备组只是换
	// 可用系（castableSkillIDs 按当前系过滤），学习本身与当前拿哪把武器无关。
	// 旧实现要求技能前缀 == PlayerSkillPrefix(st)（当前装备系），只要玩家没切到
	// 目标系就整片提示"该技能不属于当前职业系"（真机 2026-12-14 反馈）。
	if prefixes := fs2server.SchoolSkillPrefixes(st); prefixes != nil && !prefixes[fs2server.SkillDepartPrefix(uint32(n))] {
		sendTeamTip(a, h.Cfg, "该技能不属于你门派的职业系")
		return
	}
	if learnFlag == 1 {
		if st.Yuanbao < cost.Yuanbao {
			sendTeamTip(a, h.Cfg, "元宝不足，无法学习该技能")
			return
		}
		fs2server.DeductYuanbao(st, cost.Yuanbao)
	} else {
		if st.Cash < cost.Cost {
			sendTeamTip(a, h.Cfg, "金钱不足，无法学习该技能")
			return
		}
		fs2server.DeductCash(st, cost.Cost)
	}

	// 同 base（去掉末位等级）的旧技能替换。用数值比较，避免补零/不补零混淆。
	oldSkill := uint32(0)
	if n > 9 {
		base := uint32(n) / 10
		for _, old := range st.Skills {
			if old/10 == base {
				oldSkill = old
				break
			}
		}
	}
	skills := make([]uint32, 0, len(st.Skills)+1)
	for _, old := range st.Skills {
		if oldSkill != 0 && old == oldSkill {
			continue
		}
		skills = append(skills, old)
	}
	skills = append(skills, uint32(n))
	fs2server.SetSkills(st, skills)

	// 493 删旧等级（若存在）。id 用自然长度，与客户端本地表键一致。
	if oldSkill != 0 {
		if fi := h.Cfg.ByName("rpc_client_del_skill"); fi != nil {
			_ = Send(a, h.Cfg, fi.ID, []interface{}{strconv.FormatUint(uint64(oldSkill), 10)})
		}
	}
	// 490 加新技能：等级取 id 末位，不是写死 1。
	name := ""
	if data, err := skillpkg.LoadSkillData(); err == nil {
		if info := data.ByID[newID]; info != nil {
			name = info.Name
		}
	}
	if fi := h.Cfg.ByName("rpc_client_add_skill"); fi != nil {
		_ = Send(a, h.Cfg, fi.ID, []interface{}{newID, int32(n % 10), name})
	}
	// 497 全量技能列表刷新（面板/快捷栏依赖）。
	entries := make([]fs2server.SkillEntry, 0, len(st.Skills))
	for _, id := range st.Skills {
		entries = append(entries, fs2server.SkillEntry{
			ID:    strconv.FormatUint(uint64(id), 10),
			Level: int32(id % 10),
		})
	}
	if len(entries) > 0 {
		_ = a.SendOut(fs2server.BuildSkillList(entries))
	}
	// 快捷栏同步：按当前职业系回放（玩家摆过就以玩家为准，没摆过才自动铺满）。
	// 不再用 293 往空格追加：那会把玩家刻意留的空位补满，拖拽配置就失效了。
	fight := fs2server.FightShortcutEntries(st)
	_ = a.SendOut(fs2server.BuildFightShortcutPacket(fight))
	log.Printf("skill: uid=%d 学习 %s（替换旧等级 %d）", st.UID, sid, oldSkill)
}

// RegisterSkillLearnHandler 把 645 注册进 dispatch 表。
func RegisterSkillLearnHandler(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	if fi := cfg.ByName(fnServerLearnSkill); fi != nil {
		dispatch[fi.ID] = SkillLearn{Cfg: cfg}
	}
}
