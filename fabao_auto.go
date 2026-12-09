package fs2server

// fabao_auto.go —— 法宝"自动释放"型技能的每回合自动施放。
//
// 数据依据（权威源 embed/info/info_fabao_config.lua.dec 的 desc）：
//   - 8 个法宝标注「自动释放」：101 降魔杵 / 102 雾露乾坤网 / 103 劈地珠 /
//     104 万里起云烟 / 105 黑风袋 / 106 紫绶仙衣 / 107 四海瓶 / 110 招妖幡；
//   - 2 个标注「需占用人物回合，战斗中选择技能主动使用」：108 化血神刀 /
//     109 定风珠——这两类不自动，仍由玩家点法宝按钮触发。
// skills_data.json 里对应技能 desc 带「自动，」「主动，」前缀，这里按前缀判定。
//
// 触发时机：settleTurn 在玩家（含灵兽）动作全部出完之后、敌方行动之前——加盾/
// 回血类在敌方出手前生效；紧跟的全灭检查天然覆盖"一发打空"的收场。法宝不在
// 66 操作者列表（客户端从不出 op=法宝 的 325），因此这里同步驱动，不进入等待
// 窗口、不会触发 30 秒超时。

import (
	"fmt"
	"log"
	"strings"
)

// fabaoAutoSkillID 法宝技能 id = 1810000 + (typeid-100)*100 + 技能等级位。
// 例：101 的 1 级 = 1810101；110 的 3 级 = 1811003。Jingjie 钳在 1..4
// （每条法宝技能只导出 4 级）。
func fabaoAutoSkillID(typeID, jingjie uint32) string {
	if typeID < 100 || typeID > 199 {
		return ""
	}
	j := jingjie
	if j < 1 {
		j = 1
	}
	if j > 4 {
		j = 4
	}
	return fmt.Sprintf("%07d", 1810000+int(typeID-100)*100+int(j))
}

// fabaoAutoCast 让每个参战玩家的"自动释放"型法宝各在本回合自动施放一次。
// 旧实现只处理队长（primaryUID），多玩家下非队长的法宝永不自动（S2-E）。
// 单人时 playerUIDs() 只含发起者，逐字等价。
// CD 由 resolveSkill 的 SetCD 登记，key 是 caster fid（法宝 fighter_id，含
// owner + 实例 id 两段编码，S2-38）——每个玩家的法宝各自记账，跨玩家实例 id
// 撞号也不再互相阻塞。
func (s *Server) fabaoAutoCast(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	if fs == nil {
		return
	}
	for _, uid := range fs.playerUIDs() {
		s.fabaoAutoCastFor(fs, uid, tables)
	}
}

// fabaoAutoCastFor 单个玩家的法宝自动施放（原 fabaoAutoCast 函数体）。
// 施法/发包都走 BattleState 层，与传入哪个会话无关（castPlan 只读 sess.battle），
// 这里仍优先取该玩家自己的会话，便于后续按人下发时语义正确。
func (s *Server) fabaoAutoCastFor(fs *BattleState, uid uint32, tables *FightTables) {
	p := fs.playerOfUID(uid)
	if p == nil || p.St == nil || p.St.FightFabaoID == 0 {
		return
	}
	fa := fs.fabaoInstance(p.UID, p.St.FightFabaoID)
	if fa == nil {
		return
	}
	sid := fabaoAutoSkillID(fa.TypeID, fa.Jingjie)
	if sid == "" {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	info := data.ByID[sid]
	if info == nil || !strings.HasPrefix(info.Desc, "自动") {
		return // 主动型（化血神刀/定风珠）不自动，等玩家点
	}
	fid := fabaoFighterID(p.UID, fa.FabaoID)
	if left, ok := fs.Ctx.CDLeft(fid, sid); ok && left > 0 {
		return
	}
	// 点选目标取第一个存活敌人（保护单位不可点选，跳过）；具体打谁由技能 target
	// （速度最快/血量最低等）决定
	order := int32(0)
	for _, e := range fs.Enemies {
		if e.HP > 0 && !e.Protected {
			order = e.Order
			break
		}
	}
	if order == 0 {
		return
	}
	// 结算需要一个能取到 fs 的会话：优先该玩家自己，其次任一参战者
	// （castPlan/resolveOperatorCmd 只读 sess.battle）。全员离线时无下行通道，
	// 静默跳过（离线玩家的法宝下回合再试）。
	sess := fs.sessionOf(uid)
	if sess == nil {
		sess = s.lookupSession(uid)
	}
	if sess == nil {
		sess = fs.anySession()
	}
	if sess == nil {
		return
	}
	cmd := FightCmd{OpID: fid, Action: "fabao", SkillID: sid, Force: 2, Order: order}
	log.Printf("fight: [法宝] uid=%d 自动施放 %s（%s，typeid=%d 级=%d）", uid, info.Name, sid, fa.TypeID, fa.Jingjie)
	s.resolveOperatorCmd(sess, cmd, tables)
}
