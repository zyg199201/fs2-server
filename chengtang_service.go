package fs2server

// chengtang_service.go —— 成汤之乱活动服务方法。
// 这些方法原先挂在 Server 上；按业务域拆入 ChengtangService，通过嵌入 *Server 访问运行时。

import (
	zhenfacfg "fs2server/internal/zhenfa"
	"log"
	"math/rand"
	"time"
)

type ChengtangService struct {
	*Server
}

// Chengtang 返回成汤之乱服务视图（无自有状态，零值 Server 也可安全使用）。
func (s *Server) Chengtang() *ChengtangService {
	return &ChengtangService{Server: s}
}

// SpawnChengtangBosses 启动刷放：注册全部刷放点的实体菜单，并把妖仆推给
// 已在该场景的在线玩家（其余玩家进场景时由 pushSceneNPCsImpl 补推）。
// 妖仆常驻不消失；重启后由启动流程重建，无持久化（act_unlimit=1）。
func (m *ChengtangService) SpawnChengtangBosses() {
	cfg := LoadChengtangConfig()
	if cfg == nil || m.World == nil {
		return
	}
	for i, sc := range cfg.Scenes {
		m.registerChengtangMenu(i)
		id := chengtangSpotEntityID(i)
		for _, a := range m.World.AllOnline() {
			if a == nil || a.State == nil || a.State.SceneID != sc.SceneID {
				continue
			}
			if sess := m.lookupSession(a.State.UID); sess != nil {
				m.pushChengtangPackets(sess, id, cfg, cfg.Scenes[i])
			}
		}
		log.Printf("chengtang: 妖仆驻扎 scene=%d(%s) pos=(%d,%d) 实体=%d",
			sc.SceneID, sc.Name, sc.X, sc.Y, id)
	}
}

// pushChengtangPackets 给单个玩家下发妖仆实体 4 包（与斩妖怪/静态 NPC 同口径）：
// player_detail + add_npc + player_info + 金名。
func (m *ChengtangService) pushChengtangPackets(sess *session, id int32, cfg *ChengtangConfig, spot ChengtangScene) {
	if sess == nil {
		return
	}
	m.sendPacket(sess, BuildPlayerDetail(id, cfg.Boss.Icon, PlayerDetailVersion, 1, cfg.Boss.Name, "", "", 1, 1))
	m.sendPacket(sess, BuildAddNPC(id, cfg.Boss.Icon, cfg.Boss.Name, spot.X, spot.Y, "", NpcDirFor(sess, spot.X, spot.Y)))
	m.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", cfg.Boss.Name, 0))
	m.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
}

// registerChengtangMenu 登记妖仆菜单：挑战 / 离开。
// 菜单动作 chengtang_fight 携带刷放点下标，HandleMenuReturn 按它定位场景。
func (m *ChengtangService) registerChengtangMenu(spotIndex int) {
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
func (m *ChengtangService) chengtangPushForScene(sess *session, sceneID int32) {
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	for i, sc := range cfg.Scenes {
		if sc.SceneID != sceneID {
			continue
		}
		m.pushChengtangPackets(sess, chengtangSpotEntityID(i), cfg, sc)
	}
}

// collectChengtangParticipants 收集参战者（触发者永远排第一）。判定与
// startFightFromNPC 完全同口径：同场景、队伍正常状态（暂离不拉）、未在战斗、
// 有活跃连接。单独成函数是刻意的：不改动 startFightFromNPC 签名/行为
// （它被斩妖与普通战斗复用，回归面最小）。
func (m *ChengtangService) collectChengtangParticipants(st *PlayerState) []uint32 {
	uids := []uint32{st.UID}
	if m.Teams != nil {
		if team := m.Teams.ByUID(st.UID); team != nil {
			for _, id := range m.Teams.MemberUIDs(st.UID) {
				if id == st.UID {
					continue
				}
				// 暂离不拉；不在队伍/状态异常同样跳过。
				if ms, ok := m.Teams.MemberStateOf(id); !ok || ms != TeamMemberNormal {
					continue
				}
				if m.World == nil {
					continue
				}
				other := m.World.ByUID(id)
				if other == nil || other.State == nil || other.State.SceneID != st.SceneID {
					continue
				}
				if m.IsInBattle(id) {
					continue
				}
				// 活跃连接才有 session；掉线/未登录成员不拉。
				if m.lookupSession(id) == nil {
					continue
				}
				uids = append(uids, id)
			}
		}
	}
	return uids
}

// startChengtangFight 挑战入口（HandleMenuReturn 的 "chengtang_fight" 调用）。
// 校验顺序：等级门槛 → 整队收集（含 IsInBattle 过滤）→ 参考等级 → 每日次数 → 开战。
// 不强制组队：单人可打（文档 §6.4）。
//
// v2 口径：
//   - 参考等级：solo=发起者等级；组队=全队平均（四舍五入），下限 min_level；
//   - 每日限制：每人各扣各的额度（开战时扣，失败也算）；次数用完仍可打，
//     只是结算时零掉落（个人判定，不拦全队）。
func (m *ChengtangService) startChengtangFight(sess *session, spotIndex int) {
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
		m.sendPacket(sess, BuildNPCTalk(cfg.Boss.Icon, cfg.Boss.Name, "",
			"以你如今的修为，还近不得它的身（需"+itoaI32(cfg.MinLevel)+"级以上）。"))
		return
	}
	if m.IsInBattle(st.UID) {
		return
	}
	uids := m.collectChengtangParticipants(st)
	// 参考等级：solo=发起者；组队=全队平均（四舍五入），下限 min_level。
	refLevel := int32(st.Level)
	if len(uids) > 1 {
		total := int64(0)
		for _, u := range uids {
			if other := m.World.ByUID(u); other != nil && other.State != nil {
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
		if other := m.World.ByUID(u); other != nil && other.State != nil {
			consumeChengtangDailyCnt(other.State, cfg)
			if osess := m.lookupSession(u); osess != nil && osess.actor != nil {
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
	m.Fight().StartPartyFight(sess, parts, buildChengtangEnemies(cfg, refLevel, int32(len(uids)), rng),
		FightOpts{Mode: FightModeChengtang, CopyID: spot.SceneID})
}

// sendChengtangLoginTip 登录时向单个玩家发一条活动提示（login.go 步骤 12.10）。
// 钩子 ChengtangChatTo 由 main 注入；nil 时静默跳过（测试环境不接公告）。
func (m *ChengtangService) sendChengtangLoginTip(a *PlayerActor) {
	if m.Server == nil || a == nil {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil || m.ChengtangChatTo == nil {
		return
	}
	m.ChengtangChatTo(a, chengtangLoginTipText(cfg))
}

// broadcastToAll 全服广播原语：遍历在线玩家逐个单发聊天行。
// ChengtangChatTo 由 main 注入（根包不能 import handlers）；nil 时静默跳过。
func (m *ChengtangService) broadcastToAll(msg string) {
	if m.Server == nil || m.ChengtangChatTo == nil || m.World == nil {
		return
	}
	for _, a := range m.World.AllOnline() {
		m.ChengtangChatTo(a, msg)
	}
}

// RunChengtangBroadcastTicker 播报循环：每轮从 [min, max] 均匀随机取间隔，
// 到点向全服发一条公告后重新随机。文案用配置模板。播报只是氛围，不刷怪不撤怪。
// stop 关闭即退出；随机源可注入（测试用固定种子）。
func (m *ChengtangService) RunChengtangBroadcastTicker(stop <-chan struct{}, r *rand.Rand) {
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
		m.broadcastToAll(chengtangSpotText(cfg, cfg.Scenes[i].Name))
	}
}

// chengtangVictoryReport 战胜战报（FinishFight 收场时调用一次，天然不重复）。
// 队伍名取触发者（slot0/触发方 primary）；场景名按妖仆所在图（fs.CopyID）。
func (m *ChengtangService) chengtangVictoryReport(fs *BattleState) {
	if m.Server == nil || fs == nil || m.ChengtangChatTo == nil {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	team := ""
	if st := m.PlayerOf(fs.primaryUID()); st != nil {
		team = st.Name
	}
	if team == "" {
		team = "侠士们"
	}
	sceneName := cfg.SceneNameByID(fs.CopyID)
	m.broadcastToAll(chengtangVictoryText(cfg, team, sceneName))
}

// onChengtangFightEnd 成汤之乱按人结算（onFightEnd 在回城包之后调用，与玄关
// 同层）。v2 口径：
//   - 无经验（用户 2026-12-08 拍板去掉）；
//   - 胜利且当日次数未超限时发奖励：每人 roll 2~5 件（solo 与组队同口径），
//     从池按权重抽（tier 过滤 + cTypes 变体）；超限零掉落；失败零掉落。
func (m *ChengtangService) onChengtangFightEnd(uid uint32, win bool) {
	if !win {
		return
	}
	cfg := LoadChengtangConfig()
	if cfg == nil {
		return
	}
	sess := m.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	// 每日限制：开战时已扣次数，扣后值 1..daily_limit 是全奖场。
	//（0 = 配置不限次，恒有奖。）
	if cfg.DailyLimit > 0 && st.ChengtangDailyCnt > cfg.DailyLimit {
		if m.SystemTip != nil {
			m.SystemTip(sess.actor, "今日挑战次数已用完，明日再来领取战利品吧。")
		}
		log.Printf("chengtang: uid=%d 胜利但每日次数已用完（%d/%d），零掉落", uid, st.ChengtangDailyCnt, cfg.DailyLimit)
		return
	}
	m.grantChengtangLoot(sess, cfg)
}

// grantChengtangLoot 奖励发放：每人 roll count_min..count_max 件（2~5），
// 每件从「Tier==0 或 Tier==参考等级境界档」的合格条目按权重抽；条目配了
// CTypes 则从变体里随机选一个实际发放（装备盒族同档多来源/兽笼同档五种族）。
// 数量 Count..CountMax（CountMax>Count 时均匀随机）。
func (m *ChengtangService) grantChengtangLoot(sess *session, cfg *ChengtangConfig) {
	if m.Server == nil || m.ItemGrant == nil || sess == nil || sess.actor == nil {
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
			count += rand.Int31n(it.CountMax - it.Count + 1)
		}
		if err := m.ItemGrant(sess.actor, cType, uint32(count)); err != nil {
			log.Printf("chengtang: uid=%d 物品入包失败 ctype=%s: %v", st.UID, cType, err)
			continue
		}
		got++
		log.Printf("chengtang: uid=%d 掉落 %s×%d（%s）", st.UID, cType, count, it.CType)
	}
	// 杀妖活动额外掉落祭炼材料（按玩家当前境界）。
	for _, it := range zhenfacfg.FazhenActivityLoot(int32(st.JIngjie)) {
		if err := m.ItemGrant(sess.actor, it.Item, it.Count); err != nil {
			log.Printf("chengtang: uid=%d 祭炼材料入包失败 ctype=%s: %v", st.UID, it.Item, err)
			continue
		}
		got++
		log.Printf("chengtang: uid=%d 祭炼材料 %s×%d", st.UID, it.Item, it.Count)
	}
	if got > 0 && m.SystemTip != nil {
		m.SystemTip(sess.actor, "获得战利品！")
	}
}
