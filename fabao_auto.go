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
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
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
func (svc *FabaoService) fabaoAutoCast(sess *session, tables *fightpkg.FightTables) {
	fs := sess.getBattle()
	if fs == nil {
		return
	}
	for _, uid := range fs.playerUIDs() {
		svc.fabaoAutoCastFor(fs, uid, tables)
	}
}

// fabaoAutoCastFor 单个玩家的法宝自动施放（原 fabaoAutoCast 函数体）。
// 施法/发包都走 BattleState 层，与传入哪个会话无关（castPlan 只读 sess.battle），
// 这里仍优先取该玩家自己的会话，便于后续按人下发时语义正确。
func (svc *FabaoService) fabaoAutoCastFor(fs *BattleState, uid uint32, tables *fightpkg.FightTables) {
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
	data, err := skillpkg.LoadSkillData()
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
	// 点选位与技能阵营一致：伤害/减益类点第一个存活敌人；己方回血/加盾类
	// （1810601 氤氲紫气/1810701 四海升平/1811001 万妖降服等）点己方目标。
	// 此前一律填敌方 Force=2,Order=敌人位，导致服务端已按 ally 正确回血，
	// 13 放法包却仍指向敌方——客户端像是对敌人施放治疗（录像 18:04 四海升平）。
	defs := data.EffectDefsOf(sid)
	force, order, ok := fabaoAutoClickTarget(fs, p, fid, info, defs)
	if !ok {
		return
	}
	// 结算需要一个能取到 fs 的会话：优先该玩家自己，其次任一参战者
	// （castPlan/resolveOperatorCmd 只读 sess.battle）。全员离线时无下行通道，
	// 静默跳过（离线玩家的法宝下回合再试）。
	sess := fs.sessionOf(uid)
	if sess == nil {
		sess = svc.lookupSession(uid)
	}
	if sess == nil {
		sess = fs.anySession()
	}
	if sess == nil {
		return
	}
	cmd := FightCmd{OpID: fid, Action: "fabao", SkillID: sid, Force: force, Order: order}
	log.Printf("fight: [法宝] uid=%d 自动施放 %s（%s，typeid=%d 级=%d）", uid, info.Name, sid, fa.TypeID, fa.Jingjie)
	svc.Fight().resolveOperatorCmd(sess, cmd, tables)
}

// fabaoAutoClickTarget 计算自动法宝 13 放法包的点选位（Force/Order）。
// 优先按技能目标声明判阵营（顶层 target 优先，缺省取首条效果 target，再按
// desc「己方」兜底）；己方类技能挑己方目标（sort/single 取解析器实际目标，
// 否则施法者英雄，英雄倒下再扫 force=1 存活单位），避免把治疗/护盾动画
// 指到敌方头上。敌方类沿用旧口径：第一个未受保护的存活敌人。
func fabaoAutoClickTarget(fs *BattleState, p *FightPlayer, fid int32, info *skillpkg.SkillData, defs []skillpkg.EffectDef) (force, order int32, ok bool) {
	ctx := fs.Ctx
	if ctx == nil {
		return 0, 0, false
	}
	spec := scopeTargetSpec(info)
	if spec == nil {
		for _, d := range defs {
			if s := parseTargetSpec(mapOf(d.Params["target"])); s != nil {
				spec = s
				break
			}
		}
	}
	allySide := false
	if spec != nil {
		allySide = spec.Side == "ally" || spec.Side == "self"
	} else if info != nil && strings.Contains(info.Desc, "己方") {
		allySide = true
	}
	if allySide {
		// ally sort/single 用与结算同一套目标解析器挑实际目标，13 动画落点
		// 与 4 回血行目标保持一致；只传 force=2 的假点选位，single 走己方兜底。
		if spec != nil && spec.Side == "ally" && (spec.Selector == "sort" || spec.Selector == "single") {
			if ts := resolveTargets(ctx, spec, fid, 2, 0); len(ts) > 0 {
				if f, o, has := ctx.PositionOf(ts[0]); has {
					return f, o, true
				}
			}
		}
		if p != nil && p.HeroFID != 0 {
			if hp, _, has := ctx.HPInfoOf(p.HeroFID); has && hp > 0 {
				if f, o, hasPos := ctx.PositionOf(p.HeroFID); hasPos {
					return f, o, true
				}
			}
		}
		for o := int32(1); o <= 30; o++ {
			if id, has := ctx.FighterAt(1, o); has {
				if hp, _, hpOK := ctx.HPInfoOf(id); hpOK && hp > 0 {
					return 1, o, true
				}
			}
		}
		return 0, 0, false
	}
	for _, e := range fs.Enemies {
		if e.HP > 0 && !e.Protected {
			return 2, e.Order, true
		}
	}
	return 0, 0, false
}
