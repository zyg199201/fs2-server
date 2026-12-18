package fs2server

import (
	"strings"

	"fs2server/internal/protocol"
)

// shajie_entry.go —— 乙阶段「组队进杀劫副本」进本入口（NPC 菜单侧，第一批）。
//
// 范围（本批只做入口，不含 998 收票 → 991 loading + 28 切场景，那是 E4）：
//   - 副本传送 NPC 的菜单选项：查询杀劫 / 进入副本 / 算了；
//   - 「查询杀劫」→ 回 651 副本列表（副本名只读 shajie_data.json，Go 里不硬编码）；
//   - 「进入副本」→ 调公开的 VoteManager.StartVote/SetCopyID 起票。
//
// 面板打开结论（真机证据，不造协议）：
//   - 客户端 net/group.lua.dec:45 `rpc_client_shajie_info` 只调
//     get_panel("shajie_query_panel"):set_shajie_list(list)，**不 open**；
//   - 唯一的 open 在 panel/main/team_shajie.lua.dec:452-455 的 btn_detail 点击里，
//     由客户端自己 open；
//   - 全仓 net/*.lua.dec 无「打开 shajie_query_panel / team_shajie_panel」的 S2C。
//   故服务端只能回数据，面板打开需客户端侧触发。
//
// 995 广播（rpc_client_shajie_pop_vote_dialog）属 E3 worker 的范围，本文件不实现，
// 只调用 VoteManager 的公开方法；缺口在交付报告里说明。

// shajieInfoRPC 是 651 的 rpc.cfg 函数名（client → 服务端下发）。
const shajieInfoRPC = "rpc_client_shajie_info"

// ShajieInfoValues 构造 651 rpc_client_shajie_info 的 wire values：
// 1 个 class112 数组（每项 shajie_name / open_time）。
//
// handlers/shajie.go 的 ShajieInfoReq 回同一份形状；抽成根包公共函数，
// 供 NPC 菜单「查询杀劫」入口复用，副本名只从权威主表读。
func (d *ShajieDataFile) ShajieInfoValues() []interface{} {
	names := d.Names()
	infos := make([]interface{}, 0, len(names))
	for _, name := range names {
		infos = append(infos, map[string]interface{}{
			"shajie_name": name,
			"open_time":   int32(0), // 0 = 常开（与 handlers/shajie.go 口径一致）
		})
	}
	return []interface{}{infos}
}

// ShajieCopyForNPC 按 NPC 标题从权威副本表反查副本名与表内序号。
//
// 副本名只从 shajie_data.json 读，Go 里不硬编码中文副本名；
// title 形如「午门法场传送人」→「午门法场」。多个名字同时命中时取最长的一个，
// 避免短名（如「东海」）抢在长名前面。copyID 用权威表顺序的 1-based 序号，
// 数据驱动，不写死数字；E4 若要对账 info_shajiecopy 的 copy_id 再单独映射。
// title 不含任何副本名时返回 ("", 0)，调用方据此给出友好提示而非起票。
func ShajieCopyForNPC(n NPC, data *ShajieDataFile) (string, int32) {
	if data == nil || n.Title == "" {
		return "", 0
	}
	bestName, bestID := "", int32(0)
	for i, name := range data.Names() {
		if name == "" || !strings.Contains(n.Title, name) {
			continue
		}
		if len(name) > len(bestName) {
			bestName = name
			bestID = int32(i + 1)
		}
	}
	return bestName, bestID
}

// replyShajieInfoFromMenu 处理菜单「查询杀劫」：回 651 副本列表。
// 面板打开由客户端 btn_detail 触发（见文件头），服务端只回数据，不造 S2C。
func (svc *ShajieService) replyShajieInfoFromMenu(sess *session) {
	if svc.Server == nil || svc.RpcCfg == nil {
		return
	}
	fi := svc.RpcCfg.ByName(shajieInfoRPC)
	if fi == nil {
		return
	}
	data, err := LoadShajieData()
	if err != nil {
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, data.ShajieInfoValues())
	if err != nil {
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// startShajieVoteFromMenu 处理菜单「进入副本」：走组队进本准入，只调公开 VoteManager 方法。
//
// act.Args[0] = 副本名（string，来自 shajie_data.json），Args[1] = copyID（int32，权威表序号）。
// 队伍不存在 / 起票失败（如单人队）都给一句 NPC 话反馈，不崩、不臆造流程。
func (svc *ShajieService) startShajieVoteFromMenu(sess *session, st *PlayerState, npcName string, npcIcon int32, args []interface{}) {
	if svc.Server == nil || sess == nil || st == nil {
		return
	}
	copyName := ""
	var copyID int32
	if len(args) > 0 {
		copyName, _ = args[0].(string)
	}
	if len(args) > 1 {
		copyID, _ = args[1].(int32)
	}
	feedback := func(msg string) {
		// 使用 NPC 自己的头像，而不是硬编码的镇国府角色头像（10001）
		svc.sendPacket(sess, BuildNPCTalk(npcIcon, npcName, "", msg))
	}
	if svc.Teams == nil || svc.Votes == nil {
		feedback("杀劫副本暂未开放。")
		return
	}
	// 暂离者优先走「直接重进」（不投票，按存档接着打）—— 用户拍板口径。
	// 不适用（非暂离者 / 无有效进度锚点）时 handled=false，继续下面的正常起票。
	if svc.ShajieReenter != nil {
		if handled, msg := svc.ShajieReenter(st.UID); handled {
			if msg != "" {
				feedback(msg)
			}
			return
		}
	}
	team := svc.Teams.ByUID(st.UID)
	if team == nil {
		feedback("进入杀劫副本需要先组队。")
		return
	}
	// 人数下限按副本权威数据：solo 副本（梦境朝歌）1 人即可起票，其余仍 2 人。
	minMembers := 2
	if data, err := LoadShajieData(); err == nil && data.SoloCopy(copyName) {
		minMembers = 1
	}
	if !svc.Votes.StartVoteWithMin(team.ID, team, minMembers) {
		if minMembers == 1 {
			// 单人副本也要在队伍里（客户端投票窗与进本链路都按队伍走），只是不要求第二人。
			feedback("进入杀劫副本需要先组队（单人副本可一人成队）。")
		} else {
			feedback("杀劫副本至少需要两名队员。")
		}
		return
	}
	if copyID > 0 {
		svc.Votes.SetCopyID(team.ID, copyID)
	}
	// 副本权威名落库：E3 的 995 vote_info_t.shajie_name 用它预贴
	// "新ui/loading/<name>_N.fsi"，空串会导致 loading 图缺失。
	if copyName != "" {
		svc.Votes.SetCopyName(team.ID, copyName)
	}
	// 向全队广播 995 rpc_client_shajie_pop_vote_dialog（弹出投票窗）。
	// 根包不能反向 import handlers，走 main.go 注入的 hook；难度/掉落模式本
	// 菜单路径没有客户端 999 参数，传空串（客户端 vote_info_t 只用其显示，
	// 真正设置仍以队友在投票面板上的操作为准）。nil = 未接线环境，安全跳过。
	if svc.VoteDialogBroadcaster != nil {
		svc.VoteDialogBroadcaster(st.UID, "", "")
	}
	if copyName != "" {
		feedback("已向队伍发起「" + copyName + "」杀劫副本投票，请等待队友确认。")
	} else {
		feedback("已向队伍发起杀劫副本投票，请等待队友确认。")
	}
}
