package fs2server

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"fs2server/internal/protocol"
)

// fight_panel.go —— 战斗内任务追踪面板（649 rpc_client_group_update_task_desc）。
//
// 为什么需要它：东海 BOSS 战的机制是「不喊就不知道」的类型——器魂在给主怪加成、
// 三小龙出阵后绿龙之毒会传染、本相现形后哪吒每回合助战。头顶喊话只能覆盖瞬间，
// 面板负责持续可见：主怪还剩多少血、还有几具器魂在位。玩家扫一眼追踪栏就知道
// 「先拆器魂还是先打本体」。
//
// 去重口径：只在「十个百分点台阶」或「器魂数」变化时推送，不是每回合都推。
// 客户端 set_task_info 收到同一条文本会重复刷新追踪栏，刷屏比不刷更糟。

// battlePanelPID 649 rpc_client_group_update_task_desc 的 rpc.cfg 名称。
const battlePanelFn = "rpc_client_group_update_task_desc"

// SendBattlePanelDesc 给单个参战者发 649（desc, state）。state 恒 0：
// 战斗内的追踪项永远「未完成」，副本完成由推进节点时另发。
func (svc *FightService) SendBattlePanelDesc(uid uint32, desc string) {
	if svc.Server == nil || svc.RpcCfg == nil || desc == "" {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	fi := svc.RpcCfg.ByName(battlePanelFn)
	if fi == nil {
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{desc, int32(0)})
	if err != nil {
		log.Printf("fight_panel: 649 打包失败 uid=%d: %v", uid, err)
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// battlePanelValues 算出面板模板需要的两个数：主怪血量百分比、存活器魂数。
// 器魂口径 = support_only（只挂增益不出手）；主怪口径 = is_boss 且存活。
// battlePanelValues 算出面板模板需要的两个数：主怪血量百分比、存活器魂数。
// 器魂口径 = support_only（只挂增益不出手）；主怪口径 = is_boss 且存活。
// 配了魂能的副本（临潼关噬魂魔）第二段改显示魂能层数：同一个 {k}，语义由
// 「还剩几具器魂」换成「魂能几层」，玩家看到的是同一个位置上的威胁计量。
func battlePanelValues(fs *BattleState) (pct, supports int32, hasBoss bool) {
	for _, e := range fs.Enemies {
		if e == nil || e.HP <= 0 {
			continue
		}
		if e.IsBoss && !hasBoss && e.MaxHP > 0 {
			hasBoss = true
			pct = e.HP * 100 / e.MaxHP
		}
		if e.SupportOnly {
			supports++
		}
	}
	if fs.SoulCfg != nil {
		supports = fs.SoulEnergy
	}
	return pct, supports, hasBoss
}

// buildBattlePanel 把模板里的 {p} / {k} 换成当前值。模板里出现 {p} 但主怪已死时
// 返回空串（面板没意义了，不要留一句「0%」误导玩家说还能打）。
func buildBattlePanel(tmpl string, pct, supports int32, hasBoss bool) string {
	if tmpl == "" {
		return ""
	}
	if strings.Contains(tmpl, "{p}") && !hasBoss {
		return ""
	}
	out := strings.ReplaceAll(tmpl, "{p}", strconv.Itoa(int(pct)))
	out = strings.ReplaceAll(out, "{k}", strconv.Itoa(int(supports)))
	return out
}

// refreshBattlePanel 按需推送 649：台阶/器魂数没变就不推。首次一定推。
func (svc *FightService) refreshBattlePanel(fs *BattleState) {
	if fs == nil || fs.PanelDesc == "" || !fs.Active {
		return
	}
	pct, supports, hasBoss := battlePanelValues(fs)
	text := buildBattlePanel(fs.PanelDesc, pct, supports, hasBoss)
	if text == "" {
		return
	}
	sig := fmt.Sprintf("%d|%d", pct/10, supports)
	fs.panelMu.Lock()
	if fs.panelSig == sig {
		fs.panelMu.Unlock()
		return
	}
	fs.panelSig = sig
	fs.panelMu.Unlock()

	sessions := fs.sessionsSnapshot()
	for uid := range sessions {
		svc.SendBattlePanelDesc(uid, text)
	}
}
