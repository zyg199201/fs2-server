package fs2server

// chengtang.go —— 成汤之乱：三图常驻世界 boss「妲己的妖仆」+ 随机全服播报。
//
// 玩法（设计文档 docs/superpowers/specs/2026-12-07-成汤之乱-design.md）：
//   - 妖仆常驻：首阳山/金鸡岭/黄花山各一只，进图可见、点击即战、战胜不消失；
//   - 随机播报：默认 30~90 分钟全服公告一条，点名妖仆所在地图（纯氛围）；
//   - 强度两档：单人开战用 strength.solo，拉到队友（≥2 玩家）用 strength.party；
//   - 战胜发奖：经验（按等级线性）+ 物品（权重抽池），战报全服广播。
//
// 参照物：斩妖怪 spawnZhanmoMonster（动态刷怪+菜单覆盖）、startFightFromNPC
// （整队拉战）、xuanguan（配置加载与结算钩子）、杀劫 GrantShajieItem（物品入包）。

import (
	"log"
	"math"
	"math/rand"
	"strings"
	"time"
)

const (
	// chengtangEntityBase 妖仆专用实体 id 段：按配置 scenes 顺序 299990/91/92…。
	// 与斩妖怪 299999 同段（客户端对未知 id 按服务端包内容渲染的先例已验证）。
	chengtangEntityBase = int32(299990)
	// chengtangFighterID 战斗内妖仆本体 fid（避开玩家 uid、fightEnemyBase=900001、
	// 斩妖怪 299999）。单只 boss，全场景共用。
	chengtangFighterID = int32(299995)
	// chengtangMinionBase 爪牙 fid 段（299980 起，最多 12 只：2×人数 封顶按 6 人队算
	// 还有余量），与本体 299995、斩妖 299999 互不相交。
	chengtangMinionBase = int32(299980)
	// chengtangMaxMinions 爪牙数上限（防御性钳制：count_per_player × 人数，
	// 6 人队 × 2 = 12；配置被改坏时不会刷出上百只拖垮客户端）。
	chengtangMaxMinions = int32(12)
)

// chengtangSpotEntityID 第 index 个刷放点的实体 id。
func chengtangSpotEntityID(index int) int32 { return chengtangEntityBase + int32(index) }

// SpawnChengtangBosses 启动刷放：注册全部刷放点的实体菜单，并把妖仆推给
// 已在该场景的在线玩家（其余玩家进场景时由 pushSceneNPCsImpl 补推）。
// 妖仆常驻不消失；重启后由启动流程重建，无持久化（act_unlimit=1）。
func (s *Server) SpawnChengtangBosses() {
	cfg := LoadChengtangConfig()
	if cfg == nil || s.World == nil {
		return
	}
	for i, sc := range cfg.Scenes {
		s.registerChengtangMenu(i)
		id := chengtangSpotEntityID(i)
		for _, a := range s.World.AllOnline() {
			if a == nil || a.State == nil || a.State.SceneID != sc.SceneID {
				continue
			}
			if sess := s.lookupSession(a.State.UID); sess != nil {
				s.pushChengtangPackets(sess, id, cfg, cfg.Scenes[i])
			}
		}
		log.Printf("chengtang: 妖仆驻扎 scene=%d(%s) pos=(%d,%d) 实体=%d",
			sc.SceneID, sc.Name, sc.X, sc.Y, id)
	}
}

// pushChengtangPackets 给单个玩家下发妖仆实体 4 包（与斩妖怪/静态 NPC 同口径）：
// player_detail + add_npc + player_info + 金名。
func (s *Server) pushChengtangPackets(sess *session, id int32, cfg *ChengtangConfig, spot ChengtangScene) {
	if sess == nil {
		return
	}
	s.sendPacket(sess, BuildPlayerDetail(id, cfg.Boss.Icon, PlayerDetailVersion, 1, cfg.Boss.Name, "", "", 1, 1))
	s.sendPacket(sess, BuildAddNPC(id, cfg.Boss.Icon, cfg.Boss.Name, spot.X, spot.Y, ""))
	s.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", cfg.Boss.Name, 0))
	s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
}

// registerChengtangMenu 登记妖仆菜单：挑战 / 离开。
// 菜单动作 chengtang_fight 携带刷放点下标，HandleMenuReturn 按它定位场景。
func (s *Server) registerChengtangMenu(spotIndex int) {
	cfg := LoadChengtangConfig()
	if cfg == nil || spotIndex < 0 || spotIndex >= len(cfg.Scenes) {
		return
	}
	id := chengtangSpotEntityID(spotIndex)
	menu := NPCMenu{
		Name: cfg.Boss.Name, Icon: cfg.Boss.Icon,
		Title: "妖气森森，随时准备扑向过路的行人。",
		Options: []MenuOption{
			{Type: "text", Text: "挑战", State: 0},
			{Type: "text", Text: "离开", State: 0},
		},
		Actions: []MenuAction{
			{Kind: "chengtang_fight", Args: []interface{}{int32(spotIndex)}},
			{Kind: "nothing"},
		},
	}
	menuMu.Lock()
	menuTable[id] = menu
	menuMu.Unlock()
}

// chengtangPushForScene 进场景补推（pushSceneNPCsImpl 末尾调用）：玩家进入
// 妖仆所在图时补发实体。pushSceneNPCs 是进图/战斗回场/重登唯一时点，与
// 杀劫 ShajieStageSceneEntered 同一挂法。
func (s *Server) chengtangPushForScene(sess *session, sceneID int32) {
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	for i, sc := range cfg.Scenes {
		if sc.SceneID != sceneID {
			continue
		}
		s.pushChengtangPackets(sess, chengtangSpotEntityID(i), cfg, sc)
	}
}

// collectChengtangParticipants 收集参战者（触发者永远排第一）。判定与
// startFightFromNPC 完全同口径：同场景、队伍正常状态（暂离不拉）、未在战斗、
// 有活跃连接。单独成函数是刻意的：不改动 startFightFromNPC 签名/行为
// （它被斩妖与普通战斗复用，回归面最小）。
func (s *Server) collectChengtangParticipants(st *PlayerState) []uint32 {
	uids := []uint32{st.UID}
	if s.Teams != nil {
		if team := s.Teams.ByUID(st.UID); team != nil {
			for _, id := range s.Teams.MemberUIDs(st.UID) {
				if id == st.UID {
					continue
				}
				// 暂离不拉；不在队伍/状态异常同样跳过。
				if ms, ok := s.Teams.MemberStateOf(id); !ok || ms != TeamMemberNormal {
					continue
				}
				if s.World == nil {
					continue
				}
				other := s.World.ByUID(id)
				if other == nil || other.State == nil || other.State.SceneID != st.SceneID {
					continue
				}
				if s.IsInBattle(id) {
					continue
				}
				// 活跃连接才有 session；掉线/未登录成员不拉。
				if s.lookupSession(id) == nil {
					continue
				}
				uids = append(uids, id)
			}
		}
	}
	return uids
}

// buildChengtangEnemies 按参考等级与人数构造妖仆敌方阵容（v2）。
//
// 阵容：本体（Order 13）+ 全部爪牙（Order 14 起顺排）**一次性进场**
//（用户拍板：不做波次/死亡补位）。数值公式：
//   总血 = 基准输出(锚点插值) × target_rounds
//   本体 HP = 总血 × boss_hp_ratio × 人数；爪牙每只 HP = 总血 × minion_hp_ratio ÷ 2
//   本体攻/防 = 系数×等级；爪牙攻/防 = 系数×等级
// 爪牙三类循环（damage/damage/control/support），每只带完整技能组
//（buildEnemySkills 按种族池+定位组合，与玄关敌人同一条驱动路径）。
func buildChengtangEnemies(cfg *ChengtangConfig, refLevel int32, players int32, rng *rand.Rand) []*FightEnemy {
	if cfg == nil || refLevel <= 0 || players <= 0 {
		return buildFightEnemies(false)
	}
	if players > 6 {
		players = 6 // 防御性铔制：队伍上限就是 5，配置被改坏也不会刷出上百只
	}
	sc := &cfg.Scaling
	jj := int32(JingjieByLevel(uint32(refLevel)))
	grade := refLevel

	// 本体
	bossHP := cfg.ChengtangBossHP(refLevel, players)
	boss := &FightEnemy{
		ID: chengtangFighterID, Name: cfg.Boss.Name, Shape: cfg.Boss.Icon,
		HP: bossHP, MaxHP: bossHP, MP: bossHP / 2, MaxMP: bossHP / 2,
		Order: 13,
		// 攻/防必须真的带到 FightEnemy 上，否则 enemyAttrs 不注入（看
		// `if e.Attack > 0`），妖仆按常量出手——v1 就是这个根因（§13.1）。
		Attack:   int32(math.Round(sc.Boss.AttackPerLevel * float64(refLevel))),
		Defence:  int32(math.Round(sc.Boss.DefencePerLevel * float64(refLevel))),
		Speed:    int32(math.Round(sc.Boss.SpeedPerLevel * float64(refLevel))),
		Grade:    grade, Jingjie: jj,
		Role: "damage",
	}
	out := []*FightEnemy{boss}

	// 爪牙：2×人数 只，类型循环，一次性全进（Order 14 起顺排）。
	minionCount := sc.Minion.CountPerPlayer * players
	if minionCount > chengtangMaxMinions {
		minionCount = chengtangMaxMinions
	}
	minionHP := cfg.ChengtangMinionHP(refLevel)
	data, _ := LoadSkillData()
	for i := int32(0); i < minionCount; i++ {
		role := sc.Minion.Types[int(i)%len(sc.Minion.Types)]
		name := sc.Minion.Names[role]
		shape := sc.Minion.Icons[role]
		races := sc.Minion.RacePool[role]
		raceClass := races[0]
		if len(races) > 1 && rng != nil {
			raceClass = races[rng.Intn(len(races))]
		}
		// class 数字 → 种族名（SummonRaceSkillIDs 收名字）。
		raceName := chengtangRaceName(raceClass)
		me := &FightEnemy{
			ID: chengtangMinionBase + i, Name: name, Shape: shape,
			HP: minionHP, MaxHP: minionHP, MP: minionHP / 2, MaxMP: minionHP / 2,
			Order: 14 + i,
			Attack:  int32(math.Round(sc.Minion.AttackPerLevel * float64(refLevel))),
			Defence: int32(math.Round(sc.Minion.DefencePerLevel * float64(refLevel))),
			Grade:   grade, Jingjie: jj,
			Role: role,
		}
		// 技能组与玄关敌人同源：种族池 × 定位 → buildEnemySkills 组合
		//（damage 2~3 技 / control 2 控制 1 伤 / support 治疗为主）。
		if data != nil && raceName != "" {
			pool := SummonRaceSkillIDs(raceName, uint32(jj))
			me.Skills = buildEnemySkills(data, pool, role, false, rng, grade)
		}
		out = append(out, me)
	}
	return out
}

// chengtangRaceName class 数字 → 种族名（summonRaceClass 的反转映射）。
func chengtangRaceName(class int32) string {
	for name, c := range summonRaceClass {
		if int32(c) == class {
			return name
		}
	}
	return ""
}

// startChengtangFight 挑战入口（HandleMenuReturn 的 "chengtang_fight" 调用）。
// 校验顺序：等级门槛 → 整队收集（含 IsInBattle 过滤）→ 参考等级 → 每日次数 → 开战。
// 不强制组队：单人可打（文档 §6.4）。
//
// v2 口径：
//   - 参考等级：solo=发起者等级；组队=全队平均（四舍五入），下限 min_level；
//   - 每日限制：每人各扣各的额度（开战时扣，失败也算）；次数用完仍可打，
//     只是结算时零掉落（个人判定，不拦全队）。
func (s *Server) startChengtangFight(sess *session, spotIndex int) {
	cfg := LoadChengtangConfig()
	if cfg == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	if spotIndex < 0 || spotIndex >= len(cfg.Scenes) {
		return
	}
	st := sess.actor.State
	// 等级门槛（min_level 默认 21，与客户端「21级可接」口径一致）。
	if st.Level < uint32(cfg.MinLevel) {
		s.sendPacket(sess, BuildNPCTalk(cfg.Boss.Icon, cfg.Boss.Name, "",
			"以你如今的修为，还近不得它的身（需"+itoaI32(cfg.MinLevel)+"级以上）。"))
		return
	}
	if s.IsInBattle(st.UID) {
		return
	}
	uids := s.collectChengtangParticipants(st)
	// 参考等级：solo=发起者；组队=全队平均（四舍五入），下限 min_level。
	refLevel := int32(st.Level)
	if len(uids) > 1 {
		total := int64(0)
		for _, u := range uids {
			if other := s.World.ByUID(u); other != nil && other.State != nil {
				total += int64(other.State.Level)
			}
		}
		refLevel = int32((total + int64(len(uids))/2) / int64(len(uids)))
		if refLevel < cfg.MinLevel {
			refLevel = cfg.MinLevel
		}
	}
	// 每日次数：每人各扣各的（开战时扣，失败也算）。次数用完仍可参战，
	// 只影响本人奖励——由结算时 ChengtangDailyCnt <= daily_limit 判定。
	for _, u := range uids {
		if other := s.World.ByUID(u); other != nil && other.State != nil {
			consumeChengtangDailyCnt(other.State, cfg)
			if osess := s.lookupSession(u); osess != nil && osess.actor != nil {
				saveAfterRoot(osess.actor)
			}
		}
	}
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	spot := cfg.Scenes[spotIndex]
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	log.Printf("chengtang: uid=%d 挑战妖仆 scene=%d 参战=%d 参考等级=%d 爪牙=%d",
		st.UID, spot.SceneID, len(uids), refLevel, cfg.Scaling.Minion.CountPerPlayer*int32(len(uids)))
	s.StartPartyFight(sess, parts, buildChengtangEnemies(cfg, refLevel, int32(len(uids)), rng),
		FightOpts{Mode: FightModeChengtang, CopyID: spot.SceneID})
}

// chengtangLoginTipText 登录提示文案：{scenes} → 全部刷放点场景名（顿号连接）。
// 常驻玩法上线即知，不等第一个随机播报点。
func chengtangLoginTipText(cfg *ChengtangConfig) string {
	names := make([]string, 0, len(cfg.Scenes))
	for _, sc := range cfg.Scenes {
		names = append(names, sc.Name)
	}
	return strings.ReplaceAll(cfg.Broadcast.Templates.Login, "{scenes}", strings.Join(names, "、"))
}

// sendChengtangLoginTip 登录时向单个玩家发一条活动提示（login.go 步骤 12.10）。
// 钩子 ChengtangChatTo 由 main 注入；nil 时静默跳过（测试环境不接公告）。
func (s *Server) sendChengtangLoginTip(a *PlayerActor) {
	if s == nil || a == nil {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil || s.ChengtangChatTo == nil {
		return
	}
	s.ChengtangChatTo(a, chengtangLoginTipText(cfg))
}

// chengtangSpotText 播报文案：{scene} → 刷放点名。
func chengtangSpotText(cfg *ChengtangConfig, sceneName string) string {
	return strings.ReplaceAll(cfg.Broadcast.Templates.Spot, "{scene}", sceneName)
}

// chengtangVictoryText 战报文案：{team}/{scene} 替换。
func chengtangVictoryText(cfg *ChengtangConfig, team, sceneName string) string {
	return strings.ReplaceAll(strings.ReplaceAll(cfg.Broadcast.Templates.Victory,
		"{team}", team), "{scene}", sceneName)
}

// chengtangIntervalMinutes 随机播报间隔（分钟），[minM, maxM] 均匀取值。
// 独立成纯函数便于离线断言（不依赖真实时间）。
func chengtangIntervalMinutes(minM, maxM int32, r *rand.Rand) int32 {
	if r == nil {
		r = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	if maxM < minM {
		minM, maxM = maxM, minM
	}
	if minM == maxM {
		return minM
	}
	return minM + r.Int31n(maxM-minM+1)
}

// chengtangPickSpot 随机点名一个刷放点（播报只是氛围，不刷怪不撤怪）。
func chengtangPickSpot(cfg *ChengtangConfig, r *rand.Rand) ChengtangScene {
	i := 0
	if len(cfg.Scenes) > 1 {
		i = r.Intn(len(cfg.Scenes))
	}
	return cfg.Scenes[i]
}

// broadcastToAll 全服广播原语：遍历在线玩家逐个单发聊天行。
// ChengtangChatTo 由 main 注入（根包不能 import handlers）；nil 时静默跳过。
func (s *Server) broadcastToAll(msg string) {
	if s == nil || s.ChengtangChatTo == nil || s.World == nil {
		return
	}
	for _, a := range s.World.AllOnline() {
		s.ChengtangChatTo(a, msg)
	}
}

// RunChengtangBroadcastTicker 播报循环：每轮从 [min, max] 均匀随机取间隔，
// 到点向全服发一条公告后重新随机。文案用配置模板。播报只是氛围，不刷怪不撤怪。
// stop 关闭即退出；随机源可注入（测试用固定种子）。
func (s *Server) RunChengtangBroadcastTicker(stop <-chan struct{}, r *rand.Rand) {
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	if r == nil {
		r = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	for {
		minutes := chengtangIntervalMinutes(cfg.Broadcast.MinMinutes, cfg.Broadcast.MaxMinutes, r)
		timer := time.NewTimer(time.Duration(minutes) * time.Minute)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
		// 随机点名一个刷放点（常驻语义：正在为祸，而非现身）。
		i := 0
		if len(cfg.Scenes) > 1 {
			i = r.Intn(len(cfg.Scenes))
		}
		s.broadcastToAll(chengtangSpotText(cfg, cfg.Scenes[i].Name))
	}
}

// chengtangVictoryReport 战胜战报（FinishFight 收场时调用一次，天然不重复）。
// 队伍名取触发者（slot0/触发方 primary）；场景名按妖仆所在图（fs.CopyID）。
func (s *Server) chengtangVictoryReport(fs *BattleState) {
	if s == nil || fs == nil || s.ChengtangChatTo == nil {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	team := ""
	if st := s.PlayerOf(fs.primaryUID()); st != nil {
		team = st.Name
	}
	if team == "" {
		team = "侠士们"
	}
	sceneName := cfg.SceneNameByID(fs.CopyID)
	s.broadcastToAll(chengtangVictoryText(cfg, team, sceneName))
}

// onChengtangFightEnd 成汤之乱按人结算（onFightEnd 在回城包之后调用，与玄关
// 同层）。v2 口径：
//   - 无经验（用户 2026-12-08 拍板去掉）；
//   - 胜利且当日次数未超限时发奖励：每人 roll 2~5 件（solo 与组队同口径），
//     从池按权重抽（tier 过滤 + cTypes 变体）；超限零掉落；失败零掉落。
func (s *Server) onChengtangFightEnd(uid uint32, win bool) {
	if !win {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	// 每日限制：开战时已扣次数，扣后值 1..daily_limit 是全奖场。
	//（0 = 配置不限次，恒有奖。）
	if cfg.DailyLimit > 0 && st.ChengtangDailyCnt > cfg.DailyLimit {
		if s.SystemTip != nil {
			s.SystemTip(sess.actor, "今日挑战次数已用完，明日再来领取战利品吧。")
		}
		log.Printf("chengtang: uid=%d 胜利但每日次数已用完（%d/%d），零掉落", uid, st.ChengtangDailyCnt, cfg.DailyLimit)
		return
	}
	s.grantChengtangLoot(sess, cfg)
}

// grantChengtangLoot 奖励发放：每人 roll count_min..count_max 件（2~5），
// 每件从「Tier==0 或 Tier==参考等级境界档」的合格条目按权重抽；条目配了
// CTypes 则从变体里随机选一个实际发放（装备盒族同档多来源/兽笼同档五种族）。
// 数量 Count..CountMax（CountMax>Count 时均匀随机）。
func (s *Server) grantChengtangLoot(sess *session, cfg *ChengtangConfig) {
	if s == nil || s.ItemGrant == nil || sess == nil || sess.actor == nil {
		return
	}
	st := sess.actor.State
	refLevel := int32(st.Level)
	n := int(cfg.Rewards.CountMin)
	if span := int(cfg.Rewards.CountMax - cfg.Rewards.CountMin); span > 0 {
		n += int(rand.Int31n(int32(span + 1)))
	}
	got := 0
	for j := 0; j < n; j++ {
		it := rollChengtangItem(cfg, refLevel, rand.Int31n(chengtangRewardWeightSum(cfg, refLevel)))
		if it.CType == "" {
			continue
		}
		// cTypes 变体：从组内随机选一个（含 CType 本身）。
		cType := it.CType
		if len(it.CTypes) > 0 {
			cType = it.CTypes[rand.Intn(len(it.CTypes))]
		}
		count := it.Count
		if it.CountMax > it.Count {
			count += rand.Int31n(it.CountMax-it.Count+1)
		}
		if err := s.ItemGrant(sess.actor, cType, uint32(count)); err != nil {
			log.Printf("chengtang: uid=%d 物品入包失败 ctype=%s: %v", st.UID, cType, err)
			continue
		}
		got++
		log.Printf("chengtang: uid=%d 掉落 %s×%d（%s）", st.UID, cType, count, it.CType)
	}
	// 杀妖活动额外掉落祭炼材料（按玩家当前境界）。
	for _, it := range FazhenActivityLoot(int32(st.JIngjie)) {
		if err := s.ItemGrant(sess.actor, it.Item, it.Count); err != nil {
			log.Printf("chengtang: uid=%d 祭炼材料入包失败 ctype=%s: %v", st.UID, it.Item, err)
			continue
		}
		got++
		log.Printf("chengtang: uid=%d 祭炼材料 %s×%d", st.UID, it.Item, it.Count)
	}
	if got > 0 && s.SystemTip != nil {
		s.SystemTip(sess.actor, "获得战利品！")
	}
}

// chengtangEligibleItems 过滤出参考等级境界档可用的奖励条目
//（Tier==0 通用 + Tier==refTier）。池必须非空：配置校验保证每个档都有条目。
func chengtangEligibleItems(cfg *ChengtangConfig, refLevel int32) []ChengtangRewardItem {
	refTier := ChengtangTierForLevel(refLevel)
	out := make([]ChengtangRewardItem, 0, len(cfg.Rewards.Items))
	for _, it := range cfg.Rewards.Items {
		if it.Tier != 0 && it.Tier != refTier {
			continue
		}
		// 装备类等级偏移限制（用户口径：不得超过人物等级±8）：
		// 同一 tier 内跨 30 级（61~90），光按 tier 筛会让 61 级玩家
		// 开出 90 级装备穿不上（真机实证）。
		if it.LevelDelta > 0 && cfg.MaxEquipLevelDelta > 0 {
			if it.LevelDelta > refLevel+cfg.MaxEquipLevelDelta {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// chengtangRewardWeightSum 合格条目权重总和（roll 取值范围）。
func chengtangRewardWeightSum(cfg *ChengtangConfig, refLevel int32) int32 {
	total := int32(0)
	for _, it := range chengtangEligibleItems(cfg, refLevel) {
		total += it.Weight
	}
	return total
}

// rollChengtangItem 按权重从合格条目抽一件（roll ∈ [0, totalWeight)）。
func rollChengtangItem(cfg *ChengtangConfig, refLevel int32, roll int32) ChengtangRewardItem {
	items := chengtangEligibleItems(cfg, refLevel)
	total := int32(0)
	for _, it := range items {
		total += it.Weight
	}
	if total <= 0 || len(items) == 0 {
		return ChengtangRewardItem{}
	}
	roll %= total
	for _, it := range items {
		roll -= it.Weight
		if roll < 0 {
			return it
		}
	}
	return items[len(items)-1]
}
