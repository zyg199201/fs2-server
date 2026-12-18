package fs2server

import (
	shajiepkg "fs2server/internal/shajie"
	skillpkg "fs2server/internal/skill"
	"log"
	"math/rand"
)

// shajie_bridge.go —— 乙阶段 E4/E5：根包侧的最小导出桥。
//
// handlers 包与 cmd/fs2server 包都不能访问本包的未导出 session 与战斗模板，
// 这里只做**薄包装**：不改战斗引擎数值、不改已有行为，仅暴露进本/结算所需的
// Server 能力，避免为了接线把内部类型扩散出去。

// StartPartyFightByUIDs 按 uid 查当前会话后启动组队战斗。
// leaderUID 必须是队长（起票/收票者）；participants 保持队伍顺序。
func (svc *ShajieService) StartPartyFightByUIDs(leaderUID uint32, participants []int32, enemies []*FightEnemy, opts FightOpts) *BattleState {
	if svc.Server == nil {
		return nil
	}
	return svc.Fight().StartPartyFight(svc.lookupSession(leaderUID), participants, enemies, opts)
}

// GrantExpByUID 按 uid 查会话后加经验（quest.go 的 GrantExp 薄包装）。
func (svc *ShajieService) GrantExpByUID(uid uint32, exp uint32) {
	if svc.Server == nil || exp == 0 {
		return
	}
	if sess := svc.lookupSession(uid); sess != nil {
		GrantExp(sess, exp)
	}
}

// GrantSummonExpByUID 给玩家出战灵兽加历练经验（杀劫逐关经验同步给宠物）。
//
// 口径：优先出战灵兽（FightSummonID）；没有出战宠时给灵兽栏第一只。
// 满级溢出经验按既有规则转存灵葫（无葫则作废）。
func (svc *ShajieService) GrantSummonExpByUID(uid uint32, exp uint32) {
	if svc.Server == nil || exp == 0 {
		return
	}
	sess := svc.lookupSession(uid)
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
	if svc.Cfg != nil && svc.Cfg.PlayersDir != "" {
		if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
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
		out = append(out, shajieUnitToEnemy(u, hp, fightEnemyBase+int32(i), i, difficulty))
	}
	return out, true
}

// BuildShajieFightEnemiesForParty 是 BuildShajieFightEnemies 的「人数缩放」版本
// （临潼关原服口径：满队遇敌更多；2026-12-14 用户拍板补）。
//
// 只对配了 party_extra_from 的单位生效：在场人数超过阈值后，每多一人追加一个
// 复制体，站位取该单位的 party_orders（启动期已校验不与固定编成撞号）。
// partySize<=0 时等价于原函数，既有调用与测试不受影响。
func BuildShajieFightEnemiesForParty(flow *ShajieFlowDataFile, copyName, questID, difficulty string, partySize int) ([]*FightEnemy, bool) {
	base, ok := BuildShajieFightEnemies(flow, copyName, questID, difficulty)
	if !ok || partySize <= 0 {
		return base, ok
	}
	fight, found := flow.Fight(copyName, questID)
	if !found {
		return base, ok
	}
	out := base
	nextID := int32(fightEnemyBase) + int32(len(base))
	for _, u := range fight.Units {
		if u.PartyExtraFrom <= 0 || len(u.PartyOrders) == 0 || !ShajieUnitAllowed(u, difficulty) {
			continue
		}
		extra := partySize - int(u.PartyExtraFrom)
		if extra > len(u.PartyOrders) {
			extra = len(u.PartyOrders)
		}
		if extra <= 0 {
			continue
		}
		hp, hpOK := fight.UnitHP(u, difficulty)
		if !hpOK {
			continue
		}
		proto := shajieUnitToEnemy(u, hp, nextID, 0, difficulty)
		proto.ReviveLeft = -1
		for i := 0; i < extra; i++ {
			cp := *proto
			cp.ID = nextID + int32(i)
			cp.Order = u.PartyOrders[i]
			out = append(out, &cp)
		}
		nextID += int32(extra)
	}
	return out, true
}

// BuildShajieArrowDamage 取一场战斗的雷箭伤害（fights[].arrow_damage）。
func BuildShajieArrowDamage(flow *ShajieFlowDataFile, copyName, questID string) int32 {
	if flow == nil {
		return 0
	}
	if f, ok := flow.Fight(copyName, questID); ok {
		return f.ArrowDamage
	}
	return 0
}

// pickIntByDifficulty 取按难度分档的数值，缺键回退单值（回退是「不猜」：
// 数据没写这一档就用作者给的统一值，而不是拿相邻难度凑）。
func pickIntByDifficulty(m map[string]int32, difficulty string, fallback int32) int32 {
	if len(m) == 0 {
		return fallback
	}
	if v, ok := m[difficulty]; ok {
		return v
	}
	return fallback
}

// shajieUnitToEnemy 把一条编成记录转成战斗单位。主编成与阶段增援共用同一口径：
// 阶段增援若只映射 HP/Order，入场的就是「有血无攻」的白板（打不动人，一碰也不掉血），
// 客户端看到 4 个增援却毫无威胁。属性、技能、增益、变身、分裂一次带全。
func shajieUnitToEnemy(u ShajieFlowUnit, hp int32, id int32, index int, difficulty string) *FightEnemy {
	atk := pickIntByDifficulty(u.AtkByDifficulty, difficulty, u.Atk)
	def := pickIntByDifficulty(u.DefByDifficulty, difficulty, u.Def)
	speed := pickIntByDifficulty(u.SpeedByDifficulty, difficulty, u.Speed)
	qiang := u.Qiang
	if m := u.QiangByDifficulty[difficulty]; len(m) > 0 {
		qiang = m
	}
	e := &FightEnemy{
		ID: id, Name: u.Name, Shape: u.Shape,
		HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2,
		Order: u.Order, SkillID: u.Skill,
		Attack: atk, Defence: def, SpeedOverride: speed,
		Qiang: qiang, Kangxing: u.Kangxing, Chuantou: u.Chuantou,
		Grade:     u.Grade,
		Protected: u.Role == ShajieUnitProtected,
		Surrender: u.Surrender, SurrenderDelay: u.SurrenderDelayTurns,
		Invincible: u.Invincible, IsBoss: u.Boss,
		InvincibleWhile: u.InvincibleWhile,
		SupportOnly:     u.SupportOnly,
		Bubble:          u.Bubble, DeathBubble: u.DeathBubble, HPBubble: u.HPBubble,
		RallyBubble: u.RallyBubble,
	}
	// 心防流失（梦境朝歌）：流失值按难度分档，配了才落字段。
	if d := u.ProtectDrain; d != nil {
		e.ProtectDrain = pickIntByDifficulty(d.ByDifficulty, difficulty, d.Base)
		e.ProtectDrainUnit = d.Unit
	}
	// 吞噬己方单位（梦境朝歌病魔）：按名字找目标，不依赖站位 order。
	if dv := u.Devour; dv != nil && dv.EveryTurns > 0 {
		e.Devour = &DevourSpec{
			EveryTurns: dv.EveryTurns, Target: dv.Target,
			HealPct: dv.HealPct, AtkPct: dv.AtkPct,
		}
	}
	if len(u.Skills) > 0 {
		applyEnemySkills(e, u.Skills, u.Boss, index)
	}
	if u.Aura != nil {
		e.AuraStat = u.Aura.Stat
		e.AuraValue = u.Aura.Value
		// heal 是绝对数（见 applyAuraTick：e.HP += int32(heal)），所以按难度
		// 换算出的绝对值必须分难度给，否则神话场的回血只有普通档的零头。
		if v, ok := u.Aura.ByDifficulty[difficulty]; ok {
			e.AuraValue = v
		}
	}
	// 阵亡狂暴（death_enrage）：本单位倒下时给存活 BOSS 永久加成。
	if de := u.DeathEnrage; de != nil {
		e.DeathEnrageStat = de.Stat
		e.DeathEnrageValue = de.Value
	}
	if t := u.Transform; t != nil {
		e.TransformResID = t.ResID
		e.TransformHPRatio = t.HPRatio
	}
	// —— 临潼关（sj_ltg）机制 ——
	// 复生：revive_times 按难度分档（0 = 无限，>0 = 次数）。
	if u.ReviveTurns > 0 {
		e.ReviveTurns = u.ReviveTurns
		if times := pickIntByDifficulty(u.ReviveTimesByDifficulty, difficulty, u.ReviveTimes); times > 0 {
			e.ReviveLeft = times
		} else {
			e.ReviveLeft = -1
		}
	}
	e.SoulOnDeath = u.SoulOnDeath
	if s := u.Soul; s != nil {
		cp := *s
		cp.Start = pickIntByDifficulty(s.StartByDifficulty, difficulty, s.Start)
		e.Soul = &cp
	}
	e.FleeAtHPRatio = u.FleeAtHPRatio
	e.FleeOnlyIfPeerAlive = u.FleeOnlyIfPeerAlive
	e.FleeBuffAtk = u.FleeBuffAtk
	e.FleeBuffSpeed = u.FleeBuffSpeed
	if len(u.Split) > 0 {
		e.SplitBoomRatio = u.SplitBoomRatio
		e.SplitInto = toSplitSpecs(u.Split)
	}
	// 死亡刷怪（玲珑塔「桩碎刷宝剑」）：数值在开战时就按难度解析完，死亡瞬间只
	// 分配 fighter_id 与技能，避免「进场即白板」。
	if len(u.LinkDeathSpawn) > 0 {
		e.LinkSpawn = toLinkSpawnSpecs(u.LinkDeathSpawn, difficulty)
	}
	// 场景物件（冰冻岐山火堆）：可打、不解封就没法出手。
	e.Object = u.Object
	e.PurgeOnHit = u.PurgeOnHit
	e.PurgeHealRatio = u.PurgeHealRatio
	e.PurgeBubble = u.PurgeBubble
	// 定时孵化（冰冻岐山蛛卵）：产出编成在开战时就解析好，回合到点只分配 id。
	e.HatchTurns = u.HatchTurns
	e.HatchLimit = u.HatchLimit
	e.HatchBubble = u.HatchBubble
	for _, hu := range u.HatchUnits {
		e.HatchUnits = append(e.HatchUnits, HatchUnitSpec{
			Name: hu.Name, Shape: hu.Shape, HP: hu.HP, Order: hu.Order, Skill: hu.Skill,
		})
	}
	return e
}

// toLinkSpawnSpecs 把死亡刷怪编成转成战斗引擎的 LinkSpawnSpec。
// 数值按难度解析（缺档回退单值，口径与 pickIntByDifficulty 一致）；HP 已在启动期
// 校验为绝对值，这里不再做 boss 比例换算。
func toLinkSpawnSpecs(units []ShajieFlowUnit, difficulty string) []LinkSpawnSpec {
	out := make([]LinkSpawnSpec, 0, len(units))
	for _, u := range units {
		hp := pickIntByDifficulty(u.HPByDifficulty, difficulty, u.HP)
		if hp <= 0 {
			continue
		}
		out = append(out, LinkSpawnSpec{
			Name:        u.Name,
			Shape:       u.Shape,
			Order:       u.Order,
			HP:          hp,
			Atk:         pickIntByDifficulty(u.AtkByDifficulty, difficulty, u.Atk),
			Def:         pickIntByDifficulty(u.DefByDifficulty, difficulty, u.Def),
			Speed:       pickIntByDifficulty(u.SpeedByDifficulty, difficulty, u.Speed),
			Grade:       u.Grade,
			Skill:       u.Skill,
			Skills:      u.Skills,
			Bubble:      u.Bubble,
			DeathBubble: u.DeathBubble,
		})
	}
	return out
}

// applyEnemySkills 把技能 id 列表落到战斗单位上（主编成与阶段切技能组共用）。
// 1:1 下沉：数据列几个技能就产出几个 EnemySkill，顺序保持一致；buildEnemySkills
// 会按分类/上限筛掉或重排，数量不一致时退化为逐 id 构造，解析不出的 id 保留最小
// 占位 EnemySkill{ID: id}——宁可技能无效，也不要「数据里写了却没进战斗」。
func applyEnemySkills(e *FightEnemy, ids []string, boss bool, index int) {
	if e == nil || len(ids) == 0 {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return
	}
	skills := buildEnemySkills(data, ids, "", boss, rand.New(rand.NewSource(int64(index))), e.Grade)
	if len(skills) != len(ids) {
		skills = make([]EnemySkill, 0, len(ids))
		for _, sid := range ids {
			if sk, ok := newEnemySkill(data, sid, e.Grade); ok {
				skills = append(skills, sk)
			} else {
				skills = append(skills, EnemySkill{ID: sid})
			}
		}
	}
	e.Skills = skills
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
		spec := FightPhaseSpec{HPRatio: ph.HPRatio, Bubble: ph.Bubble, Skills: ph.Skills}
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
			spec.Units = append(spec.Units, shajieUnitToEnemy(u, hp, fightEnemyBase+int32(i), i, difficulty))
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
func (svc *ShajieService) PushShajieTempExitNPCAt(uid uint32, sceneID, x, y int32) {
	if svc.Server == nil {
		return
	}
	sess := svc.lookupSession(uid)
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
	svc.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
	svc.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title, NpcDirFor(sess, n.X, n.Y)))
	svc.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
	svc.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
	menu := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = menu
	menuMu.Unlock()
}

// SendShajieQuestAdd 进本任务链节点入栏 + 追踪（467/482）。
// handlers 包拿不到 session，故在根包封装；同时把节点写进 PlayerState.QuestID，
// 让客户端任务栏与服务端的“当前任务”口径一致。
func (svc *ShajieService) SendShajieQuestAdd(uid uint32, q shajiepkg.ShajieQuest, targets []TrackTarget) {
	if svc.Server == nil || q.ID == "" {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	sess.actor.State.QuestID = q.ID
	svc.sendPacket(sess, BuildAddMission(q.ID, 0))
	desc := q.Name
	if desc == "" {
		desc = q.ID
	}
	svc.sendPacket(sess, BuildTrackDesc(q.ID, 0, desc, []string{q.Background}, targets))
}

// SendShajieQuestFinish 完成并移除任务链节点（470/469）。
func (svc *ShajieService) SendShajieQuestFinish(uid uint32, q shajiepkg.ShajieQuest) {
	if svc.Server == nil || q.ID == "" {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	svc.sendPacket(sess, BuildFinishMission(q.ID))
	svc.sendPacket(sess, BuildDelMission(q.ID, 1))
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
