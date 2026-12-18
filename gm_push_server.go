package fs2server

// gm_push_server.go —— GM 会话内重推各数据域栏位的导出入口。
//
// 背景：GmPush*Fn 钩子只拿到 *PlayerActor，但灵兽栏/法宝栏/家园栏/技能列表的
// 推送函数（pushSummonBar/pushFabaoBar/pushHomeBar/sendSkillList497）都是
// 未导出方法且需要 *session（sendPacket 走 sess.wire）。这里提供 actor→内部
// lookupSession→推送 的导出包装，供 main.go 注入钩子时调用。
//
// 约束：必须在目标玩家的 actor goroutine 内调用（GmApply 已保证），内部只做
// 封包 + 发帧，不再投递消息（避免向正在处理消息的 actor 自投递死锁）。

// gmSessionOf 取 actor 对应的 session；无会话（已下线）返回 nil。
func (m *GMService) gmSessionOf(a *PlayerActor) *session {
	if m.Server == nil || a == nil {
		return nil
	}
	return m.lookupSession(a.UID)
}

// GmPushSummonBar 会话内重推灵兽栏（406 逐只）。无会话时安全跳过。
func (m *GMService) GmPushSummonBar(a *PlayerActor) {
	sess := m.gmSessionOf(a)
	if sess == nil || a.State == nil {
		return
	}
	m.Login().pushSummonBar(sess, a.State)
}

// GmPushFabaoBar 会话内重推法宝栏（1098/1099/1096/1097）。无会话时安全跳过。
func (m *GMService) GmPushFabaoBar(a *PlayerActor) {
	sess := m.gmSessionOf(a)
	if sess == nil || a.State == nil {
		return
	}
	m.Login().pushFabaoBar(sess, a.State)
}

// GmPushHomeBar 会话内重推家园栏（1165/1167/1166/1179/1183）。无会话时安全跳过。
func (m *GMService) GmPushHomeBar(a *PlayerActor) {
	sess := m.gmSessionOf(a)
	if sess == nil || a.State == nil {
		return
	}
	m.Login().pushHomeBar(sess, a.State)
}

// GmPushSkillList 会话内重推技能列表（497）+ 快捷栏。等级/学技能改动后面板刷新。
// 497 取**全部已学**（st.Skills，与登录主序列、645 学习后同口径）：客户端按三个系
// 标签分页，只发当前系可放的那批会让另外两系已学技能显示成"尚未学习"。
// 战斗页 F1..F9 由 620 单独下发，那里才按当前系过滤。无会话时安全跳过。
func (m *GMService) GmPushSkillList(a *PlayerActor) {
	sess := m.gmSessionOf(a)
	if sess == nil || a.State == nil {
		return
	}
	m.Login().sendSkillList497(sess, a.State.Skills)
	m.Login().sendFightShortcut(sess, a.State)
}

// GmPushProfile 会话内重推档案类帧：495 全量属性（等级/境界/经验等派生值）+
// 497 技能列表。改等级/经验/心法后面板数值一致。无会话时安全跳过。
//
// 495 走 BuildIAttribute(CharAttributes) 定长帧；497 与 GmPushSkillList 同口径。
func (m *GMService) GmPushProfile(a *PlayerActor) {
	if a == nil || a.State == nil {
		return
	}
	// 495 属性帧（等级/境界/经验/HP/MP 等）。
	a.SendOut(BuildIAttribute(CharAttributes(a.State)))
	// 497 技能列表（等级变化可能解锁技能档）。
	m.GmPushSkillList(a)
}
