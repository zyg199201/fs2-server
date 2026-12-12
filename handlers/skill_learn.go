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
//   - 成功后回 493（删旧）+ 490（加新）+ 497（全量技能列表）刷新面板；
//   - 等级/花费校验交给客户端（面板已按 skill_grade/cost 置灰与确认框）。

import (
	"log"
	"strconv"

	"fs2server"
	"fs2server/proto"
)

const fnServerLearnSkill = "rpc_server_learn_skill"

// SkillLearn 处理 rpc_server_learn_skill(645)。
type SkillLearn struct{ Cfg *proto.RpcConfig }

func (h SkillLearn) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || a == nil || a.State == nil {
		return
	}
	sid := ""
	for _, v := range args {
		if s, ok := v.(string); ok && s != "" {
			sid = s
		}
	}
	if sid == "" {
		return
	}
	n, err := strconv.ParseUint(sid, 10, 32)
	if err != nil || n == 0 {
		return
	}
	st := a.State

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
	st.Skills = skills

	// 493 删旧等级（若存在）。id 用自然长度，与客户端本地表键一致。
	if oldSkill != 0 {
		if fi := h.Cfg.ByName("rpc_client_del_skill"); fi != nil {
			_ = Send(a, h.Cfg, fi.ID, []interface{}{strconv.FormatUint(uint64(oldSkill), 10)})
		}
	}
	// 490 加新技能：等级取 id 末位，不是写死 1。
	newID := strconv.FormatUint(n, 10)
	name := ""
	if data, err := fs2server.LoadSkillData(); err == nil {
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