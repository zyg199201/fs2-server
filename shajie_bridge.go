package fs2server

import "log"

// shajie_bridge.go —— 乙阶段 E4/E5：根包侧的最小导出桥。
//
// handlers 包与 cmd/fs2server 包都不能访问本包的未导出 session 与战斗模板，
// 这里只做**薄包装**：不改战斗引擎数值、不改已有行为，仅暴露进本/结算所需的
// Server 能力，避免为了接线把内部类型扩散出去。

// StartPartyFightByUIDs 按 uid 查当前会话后启动组队战斗。
// leaderUID 必须是队长（起票/收票者）；participants 保持队伍顺序。
func (s *Server) StartPartyFightByUIDs(leaderUID uint32, participants []int32, enemies []*FightEnemy, opts FightOpts) *BattleState {
	if s == nil {
		return nil
	}
	return s.StartPartyFight(s.lookupSession(leaderUID), participants, enemies, opts)
}

// GrantExpByUID 按 uid 查会话后加经验（quest.go 的 GrantExp 薄包装）。
func (s *Server) GrantExpByUID(uid uint32, exp uint32) {
	if s == nil || exp == 0 {
		return
	}
	if sess := s.lookupSession(uid); sess != nil {
		GrantExp(sess, exp)
	}
}

// GrantSummonExpByUID 给玩家出战灵兽加历练经验（杀劫逐关经验同步给宠物）。
//
// 口径：优先出战灵兽（FightSummonID）；没有出战宠时给灵兽栏第一只。
// 满级溢出经验按既有规则转存灵葫（无葫则作废）。
func (s *Server) GrantSummonExpByUID(uid uint32, exp uint32) {
	if s == nil || exp == 0 {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	sid := st.FightSummonID
	if sid == 0 && len(st.Summons) > 0 {
		sid = st.Summons[0].SummonID
	}
	if sid == 0 {
		return
	}
	target := findSummonByID(st, sid)
	if target == nil {
		return
	}
	before := target.Grade
	left := SummonGainExp(target, exp)
	if left > 0 {
		StoreSummonGourd(st, SummonGourdExpType, left)
	}
	notifySummonExp(sess, st, SummonExpResult{
		Routed: true, SummonID: sid, ExpChanged: true, LevelUp: target.Grade > before,
	})
	if s.Cfg != nil && s.Cfg.PlayersDir != "" {
		if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("shajie_bridge: 灵兽经验落盘失败 uid=%d: %v", uid, err)
		}
	}
}

// BuildShajieEnemies 构造副本战斗敌人。
//
// 权威边界：shajie_data.json 只给 boss 名 / quest id，没有怪物 shape、HP、
// 技能、数量的映射表（全仓核对结果），所以**不臆造**这些数值；沿用现有
// buildFightEnemies(false) 的通用模板，仅把首只敌人的显示名替换成权威 boss 名。
// 这样真机至少能看到本关 boss，且数值仍是现有可验证的模板值。
// 若之后找到权威怪物表，只需替换本函数，调用方无需改动。
func BuildShajieEnemies(copyName, bossName string) []*FightEnemy {
	enemies := buildFightEnemies(false)
	if bossName == "" || len(enemies) == 0 {
		return enemies
	}
	out := make([]*FightEnemy, 0, len(enemies))
	for i, e := range enemies {
		cp := *e
		if i == 0 {
			cp.Name = bossName
		}
		out = append(out, &cp)
	}
	return out
}

// BuildShajieFightEnemies 按阶段流程数据（shajie_flow_data.json 的 fights）构造
// 一场副本战斗的敌方编成：单位名/外形/站位/角色/HP 全部来自数据，Go 侧不写死
// 任何副本名与任务 id。role=protected 的单位登记为保护单位（玩家单体不可选中、
// 敌方 AI 不以其为目标、死亡判负）。
//
// 无编成配置或某单位 HP 在该难度下解析不出时返回 ok=false，调用方回退
// BuildShajieEnemies 的通用模板——不臆造编成与数值。
func BuildShajieFightEnemies(flow *ShajieFlowDataFile, copyName, questID, difficulty string) ([]*FightEnemy, bool) {
	if flow == nil {
		return nil, false
	}
	fight, ok := flow.Fight(copyName, questID)
	if !ok {
		return nil, false
	}
	out := make([]*FightEnemy, 0, len(fight.Units))
	for i, u := range fight.Units {
		if !ShajieUnitAllowed(u, difficulty) {
			continue
		}
		hp, ok := fight.UnitHP(u, difficulty)
		if !ok {
			log.Printf("shajie: 战斗编成 %q/%s 单位 %q 在难度 %q 下无权威 HP，回退通用模板",
				copyName, questID, u.Name, difficulty)
			return nil, false
		}
		out = append(out, &FightEnemy{
			ID: fightEnemyBase + int32(i), Name: u.Name, Shape: u.Shape,
			HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2,
			Order: u.Order, SkillID: u.Skill,
			Protected:  u.Role == ShajieUnitProtected,
			Surrender:  u.Surrender,
			Invincible: u.Invincible,
			IsBoss:     u.Boss,
		})
		if u.Aura != nil {
			out[len(out)-1].AuraStat = u.Aura.Stat
			out[len(out)-1].AuraValue = u.Aura.Value
		}
		if t := u.Transform; t != nil {
			out[len(out)-1].TransformResID = t.ResID
			out[len(out)-1].TransformHPRatio = t.HPRatio
		}
		if len(u.Split) > 0 {
			out[len(out)-1].SplitBoomRatio = u.SplitBoomRatio
			out[len(out)-1].SplitInto = toSplitSpecs(u.Split)
		}
	}
	return out, true
}

// ShajieUnitAllowed 判断单位是否在指定难度出现（Difficulties 为空 = 全难度）。
func ShajieUnitAllowed(u ShajieFlowUnit, difficulty string) bool {
	if len(u.Difficulties) == 0 {
		return true
	}
	for _, d := range u.Difficulties {
		if d == difficulty {
			return true
		}
	}
	return false
}

// BuildShajieFightOptions 构造一场副本战斗的扩展口径（胜利方式 / 分阶段）。
// 无编成配置时返回零值，调用方保持旧行为。
func BuildShajieFightOptions(flow *ShajieFlowDataFile, copyName, questID, difficulty string) (string, []FightPhaseSpec) {
	if flow == nil {
		return "", nil
	}
	fight, ok := flow.Fight(copyName, questID)
	if !ok || len(fight.Phases) == 0 {
		return "", nil
	}
	phases := make([]FightPhaseSpec, 0, len(fight.Phases))
	for _, ph := range fight.Phases {
		spec := FightPhaseSpec{HPRatio: ph.HPRatio}
		if ph.Transform != nil {
			spec.TransformResID = ph.Transform.ResID
			spec.TransformHPRatio = ph.Transform.HPRatio
		}
		if ph.Ally != nil {
			spec.AllyDamage = ph.Ally.Damage
		}
		sub := &ShajieFlowFight{Units: ph.Spawn}
		for i, u := range ph.Spawn {
			if !ShajieUnitAllowed(u, difficulty) {
				continue
			}
			hp, ok := sub.UnitHP(u, difficulty)
			if !ok {
				log.Printf("shajie: 阶段编成 %q/%s 单位 %q 在难度 %q 下无 HP，跳过该阶段",
					copyName, questID, u.Name, difficulty)
				spec.Units = nil
				break
			}
			spec.Units = append(spec.Units, &FightEnemy{
				ID: fightEnemyBase + int32(i), Name: u.Name, Shape: u.Shape,
				HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2,
				Order: u.Order, SkillID: u.Skill, IsBoss: u.Boss,
			})
		}
		phases = append(phases, spec)
	}
	return fight.WinMode, phases
}

// toSplitSpecs 把数据层的分裂编成转成战斗引擎的 SplitEnemySpec（递归，支持
// 小宝 → 小小宝的嵌套分裂与各自的爆炸比例）。
func toSplitSpecs(units []ShajieFlowSplitUnit) []SplitEnemySpec {
	out := make([]SplitEnemySpec, 0, len(units))
	for _, sp := range units {
		out = append(out, SplitEnemySpec{
			Name: sp.Name, Shape: sp.Shape, HP: sp.HP, Order: sp.Order, SkillID: sp.Skill,
			SplitBoomRatio: sp.SplitBoomRatio, Split: toSplitSpecs(sp.Split),
		})
	}
	return out
}

// ShajieTempExitNPCID 是无队伍重登时临时“离开副本”NPC 的实体 id。
// 用 999 号槽避开 npcs.json 的真实 NPC 序号（服务端生成的 convenience 实体，
// 客户端不会把它当权威世界 NPC）。
func ShajieTempExitNPCID(sceneID int32) int32 {
	return NPCEntityID(sceneID, 999)
}

// PushShajieTempExitNPCAt 在玩家**当前**位置补一个可见的“离开副本”入口。
// SceneID 不一致的窗口（进本落盘早于异步 EnterScene）里，InitPos 并不是玩家
// 真实所在图，所以实体 id 与坐标都用 st 的当前值；点击后走 Server.ShajieLeave
// 回主表权威 ExitPos。emulator convenience，不是客户端权威世界 NPC。
func (s *Server) PushShajieTempExitNPCAt(uid uint32, sceneID, x, y int32) {
	if s == nil {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil {
		return
	}
	id := ShajieTempExitNPCID(sceneID)
	n := NPC{
		Scene:   sceneID,
		SubType: "shajie_exit",
		X:       x,
		Y:       y,
		Icon:    10001,
		Name:    "副本执事",
		Title:   "临时离开入口",
	}
	s.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
	s.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title))
	s.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
	s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
	menu := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = menu
	menuMu.Unlock()
}

// SendShajieQuestAdd 进本任务链节点入栏 + 追踪（467/482）。
// handlers 包拿不到 session，故在根包封装；同时把节点写进 PlayerState.QuestID，
// 让客户端任务栏与服务端的“当前任务”口径一致。
func (s *Server) SendShajieQuestAdd(uid uint32, q ShajieQuest, targets []TrackTarget) {
	if s == nil || q.ID == "" {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	sess.actor.State.QuestID = q.ID
	s.sendPacket(sess, BuildAddMission(q.ID, 0))
	desc := q.Name
	if desc == "" {
		desc = q.ID
	}
	s.sendPacket(sess, BuildTrackDesc(q.ID, 0, desc, []string{q.Background}, targets))
}

// SendShajieQuestFinish 完成并移除任务链节点（470/469）。
func (s *Server) SendShajieQuestFinish(uid uint32, q ShajieQuest) {
	if s == nil || q.ID == "" {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil {
		return
	}
	s.sendPacket(sess, BuildFinishMission(q.ID))
	s.sendPacket(sess, BuildDelMission(q.ID, 1))
	if sess.actor != nil && sess.actor.State != nil && sess.actor.State.QuestID == q.ID {
		sess.actor.State.QuestID = ""
	}
}

// CopyIDByName 按权威表顺序返回 1-based 副本编号（与 NPC 菜单起票口径一致）。
// 找不到返回 0，调用方不得当作有效 id。
func (d *ShajieDataFile) CopyIDByName(name string) int32 {
	if d == nil || name == "" {
		return 0
	}
	for i, c := range d.Copies {
		if c != nil && c.Name == name {
			return int32(i + 1)
		}
	}
	return 0
}
