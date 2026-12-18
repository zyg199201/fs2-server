package fs2server

// fightflow_start.go —— 技能过滤/战斗消息与开战入口（由 fightflow.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"log"
	"sort"
	"strconv"
	"strings"

	"fs2server/internal/fightbuilder"
)

// castableSkillIDs 战斗 67 技能面板的唯一过滤管道（基线 castable_skill_list
// 同口径，stub_login.py:7294）：
//  1. 剔「不可放」：被动技（export 的 Passive 标记，is_passive 同源）+ 触发型
//     技（CD==0 且无耗蓝公式——热血沸腾/火种这类服务端自动生效技，_trigger_skill
//     同判据；desc 不以「被动」开头所以 Passive 抓不到）；
//  2. 只留当前装备系：前 3 位 == departGroup[school][depart]（每门派三职业，
//     三系技能完全不同；depart 0/未知回退 11，school 不认识时不做系过滤）；
//  3. 每组只留最高级：组键 = 去末 2 位（客户端 sub(skill_id,1,-3) 同款）；
//  4. 升序输出。
//
// 技能数据加载失败时退回原表（防御性：宁可面板多显示也不开天窗）。
func castableSkillIDs(st *PlayerState) []uint32 {
	raw := st.Skills
	if len(raw) == 0 {
		return nil
	}
	prefix := ""
	if g, ok := departGroup[st.School]; ok {
		dep := st.Depart
		if dep == 0 {
			dep = departDefault
		}
		prefix = g[dep]
	}

	data, err := skillpkg.LoadSkillData()
	out := make([]uint32, 0, len(raw))
	if err != nil {
		// 数据缺失：只做系过滤，不做被动/触发剔除
		for _, sid := range raw {
			if prefix != "" && skillDepartPrefix(sid) != prefix {
				continue
			}
			out = append(out, sid)
		}
		return out
	}

	blocked := func(sid uint32, info *skillpkg.SkillData) bool {
		if info == nil {
			return false
		}
		if info.Passive {
			return true
		}
		need := strings.TrimSpace(info.Need)
		return info.CD == 0 && (need == "" || need == "0")
	}
	// 每组最高级：last digit 大者胜（基线 _top_skills 组键 sid[:-2] 同款）
	best := map[uint32]uint32{}
	for _, sid := range raw {
		if prefix != "" && skillDepartPrefix(sid) != prefix {
			continue
		}
		if blocked(sid, data.ByID[skillIDString(sid)]) {
			continue
		}
		base := sid / 10 // 去末 1 位（等级位）；7 位 id 组键即前 5 位系+技能序号
		if cur, ok := best[base]; !ok || sid%10 > cur%10 {
			best[base] = sid
		}
	}
	for _, sid := range best {
		out = append(out, sid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// skillDepartPrefix 技能 id 的系前缀（前 3 位，151=玉虚宫风火等）。
func skillDepartPrefix(sid uint32) string {
	s := strconv.FormatUint(uint64(sid), 10)
	if len(s) < 3 {
		return ""
	}
	return s[:3]
}

// skillIDString 供 LoadSkillData.ByID 查表的技能 id 字符串。
//
// 必须是**自然长度**（"6455"、"1110101"），与导出表键一致；不能用 %07d 补零。
// 补零会让 `data.ByID["0006455"]` 查不到 → castableSkillIDs 的被动过滤直接放行，
// 同时客户端 `data.skill_config["0006455"]` 也查不到 → 技能名变 "???"、等级兜底为 1
// （2026-12-12 复核，对应反馈第 5、7 条）。
func skillIDString(sid uint32) string {
	return strconv.FormatUint(uint64(sid), 10)
}

// filterCastableSkillIDs 只做「被动/无耗蓝触发技剔除 + 每组最高级」，
// 不做职业系过滤——供灵兽 67 面板复用（灵兽没有装备系）。
func filterCastableSkillIDs(ids []uint32) []uint32 {
	if len(ids) == 0 {
		return nil
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return ids
	}
	best := map[uint32]uint32{}
	for _, sid := range ids {
		if info := data.ByID[skillIDString(sid)]; info != nil {
			if info.Passive {
				continue
			}
			need := strings.TrimSpace(info.Need)
			if info.CD == 0 && (need == "" || need == "0") {
				continue
			}
		}
		// 每组（去末位等级）只保留最高级。
		base := sid / 10
		if cur, ok := best[base]; !ok || sid%10 > cur%10 {
			best[base] = sid
		}
	}
	out := make([]uint32, 0, len(best))
	for _, sid := range best {
		out = append(out, sid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// filterSummonSkillIDs 灵兽 67 面板的技能过滤（2026-12-13 修正）。
//
// 只剔「不可手动释放」的技能，判据是数据字段而不是 CD/耗蓝：
//   - info.Passive → 纯被动，本来就该走被动登记（registerSummonPassives）而不是技能栏；
//   - effect_defs **全部**是 trigger → 纯触发技（反震/高级减速/保佑这类"命中时/入场时"
//     自动生效），客户端点它没有任何可施放的效果；
//   - 混合技（trigger + damage/buff/heal，如 9601 生死劫）保留——它有可施放的部分。
//
// 旧实现直接复用 filterCastableSkillIDs 的「CD==0 && 无耗蓝 ⇒ 触发技」启发式，
// 把 8015 反馈、8035 断后、8025 百川归海、7945 嫁祸、7935 报恩、7855 自焚、
// 7715 护主 等 13 个**无 CD 无耗蓝的真主动技**一起藏掉了（面板点不到、战斗放不出）。
// 灵兽技能没有"耗蓝"约束，这条启发式只适用于人物技能，不能套到灵兽上。
//
// 组键 = 去末位等级（与 filterCastableSkillIDs 同口径），每组只留最高级。
// 技能表加载失败时原样返回（宁可多显示一条，也不让灵兽技能栏整片空白）。
func filterSummonSkillIDs(ids []uint32) []uint32 {
	if len(ids) == 0 {
		return nil
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		return ids
	}
	best := map[uint32]uint32{}
	for _, sid := range ids {
		// 归一查表：Skills 里可能是完整 id（"6183"），旧存档可能是 base（"618"）。
		info, _ := summonSkillDataLookup(data, skillIDString(sid))
		if info != nil {
			if info.Passive {
				continue
			}
			if len(info.EffectDefs) > 0 {
				onlyTriggers := true
				for _, d := range info.EffectDefs {
					if d.Type != "trigger" {
						onlyTriggers = false
						break
					}
				}
				if onlyTriggers {
					continue
				}
			}
		}
		base := sid / 10
		if cur, ok := best[base]; !ok || sid%10 > cur%10 {
			best[base] = sid
		}
	}
	out := make([]uint32, 0, len(best))
	for _, sid := range best {
		out = append(out, sid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// departGroup 门派 → 职业(depart) → 技能系 3 位前缀（基线 stub_login.py
// DEPART_GROUP 同表）：镇国府 致命/执言/问强、河洛 定远/无忧/风乱、
// 九黎 巫毒/圣巫/木正、西昆仑 重明/霜骨/雷翼、玉虚宫 风火/仁佑/天命、
// 八景宫 逍遥/混仪/太上。切换走 pid=635（login.go）。
var departGroup = map[int32]map[int32]string{
	1: {11: "111", 12: "112", 13: "113"},
	2: {11: "122", 12: "121", 13: "123"},
	3: {11: "131", 12: "132", 13: "133"},
	4: {11: "141", 12: "142", 13: "143"},
	5: {11: "151", 12: "152", 13: "153"},
	6: {11: "161", 12: "162", 13: "163"},
}

const departDefault = int32(11)

// BuildFightMsg 把命令流转成 321 帧（GBK 默认；中文命令需 UTF-8）。
func BuildFightMsg(cmds []fightbuilder.Cmd, utf8 bool) []byte {
	parts := make([]string, len(cmds))
	for i, c := range cmds {
		fs := make([]string, len(c))
		for j, v := range c {
			fs[j] = fmt.Sprint(v)
		}
		parts[i] = strings.Join(fs, ",")
	}
	return buildFightMsgString(strings.Join(parts, ";"), utf8)
}

// buildFightMsgString 构造 pid=321：[u32 len][bytes]。
// Python 用 GBK（errors=replace），个别命令（65/立即结束）用 UTF-8。
func buildFightMsgString(msg string, utf8 bool) []byte {
	p := u32LE(321)
	var b []byte
	if utf8 {
		b = []byte(msg)
	} else {
		// GBK 路径只发数字/英文，非 ASCII 用 ? 替换（与 Python errors=replace 一致）
		b = []byte(strings.Map(func(r rune) rune {
			if r < 128 {
				return r
			}
			return '?'
		}, msg))
	}
	p = append(p, u32LE(uint32(len(b)))...)
	return append(p, b...)
}

// BuildFightOperatorCmd 构造 66 可操作列表命令串。
// 客户端契约（fight_protocol.lua.dec「可操作列表」分支）：从第 2 个字段起
// 每个字段都必须是已登记 fighter_id（谁能下指令），混入其它数字会产生
// 幽灵单位。fighters 需按操作优先级排列（玩家在前，灵兽、法宝随后；
// 法宝用 fabaoFighterID 编码后的 id——T7 C3）。
func BuildFightOperatorCmd(fighters []int32) string {
	parts := make([]string, len(fighters)+1)
	parts[0] = "66"
	for i, f := range fighters {
		parts[i+1] = strconv.FormatInt(int64(f), 10)
	}
	return strings.Join(parts, ",")
}

// buildFightEnemies 按战斗类型构造敌方阵容（S3-1：从 StartFight 抽出，纯搬运）。
func buildFightEnemies(zhanmo bool) []*FightEnemy {
	if zhanmo {
		return []*FightEnemy{{ID: zhanmoFighterID, Name: "斩妖怪", Shape: 21001,
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2, Order: 13}}
	}
	// 用户 2026-12-03 指定：普通遇敌 5 个敌人，其中 2 个会释放法术
	// （道士 1510101 火海无涯 / 和尚 1510102，法系敌人在 enemyTurn 走
	// buildEnemySpellPlan，13 放法动画 + 技能表 effect_defs 效果）。
	slots := []int32{13, 8, 18, 12, 14}
	names := []string{"刀客", "剑客", "道士", "和尚", "山贼"}
	shapes := []int32{24001, 24002, 24003, 24004, 24006}
	skills := []string{"", "", "1510101", "1510102", ""}
	enemies := make([]*FightEnemy, 0, len(slots))
	for i, order := range slots {
		enemies = append(enemies, &FightEnemy{
			ID: fightEnemyBase + int32(i), Name: names[i], Shape: shapes[i],
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
			Order: order, SkillID: skills[i],
		})
	}
	return enemies
}

// FightMode 战斗来源标识：结算钩子按来源分发，避免普通战斗/副本战斗
// 误触发其他玩法的结算逻辑（玄关曾因无此标识而对所有战斗生效）。
type FightMode int32

const (
	FightModeNone     FightMode = 0 // 普通遇敌/未标注
	FightModeXuanGuan FightMode = 1 // 无极玄关挑战
	// FightModeChengtang 成汤之乱妖仆战：胜利结算走经验/物品发放+全服战报
	//（chengtang.go onChengtangFightEnd），普通遇敌/其它玩法不受影响。
	FightModeChengtang FightMode = 2
	// FightModeWanshou 万兽鼎任务魔念战：胜利只给接了对应阶段任务的玩家计数。
	FightModeWanshou FightMode = 3
	// FightModeNewbie 序章任务链战斗（杀蛇/打怪等简单战）。
	FightModeNewbie FightMode = 4
	// FightModeQuest 主线 QuestEngine 的 fight 步骤战斗：胜利推进 step 进度。
	FightModeQuest FightMode = 5
)

// FightOpts 战斗入口附加参数（S3-2 / S4 收口）。
// Zhanmo 由调用方显式传入，不再靠敌方阵容反推（旧做法"单敌且 ID 为
// zhanmoFighterID"在敌人配置变化时极易误判，影响 65 战斗目的与斩妖记功）。
type FightOpts struct {
	CopyID int32     // 副本/场景关联（暂未使用，留给乙阶段）
	Step   int32     // 战斗步骤/关卡（暂未使用，留给乙阶段）
	Mode   FightMode // 战斗来源：FightModeXuanGuan 时结算走玄关逻辑
	Zhanmo bool      // 是否斩妖战斗：决定 65 文案与胜利后的 ZhanmoKills 记功
	// WanshouStage 万兽鼎任务阶段 id（FightModeWanshou 时结算按它记击杀）。
	WanshouStage string
	// NewbieSlot 序章动态 NPC 槽位（FightModeNewbie：抓蛇环逐条打死记账）。
	NewbieSlot int32
	// AllDefendWin 智取门槛（杀劫副本 M003「守卫的抉择」，官方 2011-05 玩法口径）：
	// >0 时全队操作者主动防御连续该回合数 → 守卫放行判胜。0 = 不启用。
	AllDefendWin int32
	// WinMode 胜利口径："" = 敌方全灭；"boss" = 主怪死亡即胜，其余敌方逃跑。
	WinMode string
	// Phases 分阶段配置（BOSS 血量阈值触发）。
	Phases []FightPhaseSpec
	// AllyDamage 玩家侧助战每回合固定伤害（哪吒）。
	AllyDamage int32
	// PanelDesc 战斗内任务追踪面板模板（649）：支持 {p}=主怪血量百分比、
	// {k}=存活器魂数（配了魂能的 BOSS 则为魂能层数）。空 = 本场不刷面板。
	PanelDesc string
	// ArrowDamage 复活触发的雷箭伤害（临潼关雷震子）。0 = 不射箭。
	ArrowDamage int32
}

// FightPhaseSpec 是一场战斗的一个阶段：BOSS 血量降到 HPRatio 及以下时触发。
type FightPhaseSpec struct {
	HPRatio          float64
	Units            []*FightEnemy
	TransformResID   int32
	TransformHPRatio float64
	AllyDamage       int32
	// Bubble 阶段切换喊话（BOSS 头顶，由 shajie_flow_data.json 的 phases[].bubble 下沉）。
	Bubble string
	// Skills 阶段切技能组（phases[].skills）：非空时把 BOSS 的技能换成这一组。
	// 敖丙 P1 用冰封+水击、P2 换横扫+无为、P3 换凌梦——不切组的话三个阶段
	// 打法完全一样，「阶段」就只剩外形变化。
	Skills []string
}

// FightResult 单名参战者的战斗结果（S4-1，决策 6）。
// 甲阶段只回满血蓝/回场/斩妖记功；乙阶段在此结构上挂经验/掉落/副本进度。
type FightResult struct {
	Win bool
	// ProtectedDied 本场有保护单位（杀劫副本「殿下」）死亡：判负原因之一，
	// 副本统计（成就 31032）用。
	ProtectedDied bool
	// Enemies 本场敌方单位的结算快照：杀劫副本成就（31030 同回合死亡 /
	// 31031 未变身死亡 / 31032 保护单位死亡）按它判定。
	Enemies []EnemyFightStat
	// DevourCount 本场 BOSS 吞掉己方单位的次数（梦境朝歌成就 31019 用：
	// 0 次 = 病魔还没吃到邪恶双子就被打死了）。
	DevourCount int32
	// SoulEnergyMax 本场魂能曾达到的最高层数（临潼关 31023「燃烧灵魂」用：
	// 在魂能 ≥5 的情况下取胜）。
	SoulEnergyMax int32
	// ArrowTimes 雷箭每次发射的 unix 秒（临潼关 31022「1 分钟内射出三箭」用）。
	ArrowTimes []int64
	// FledNames / FleePeerHPPct 本场逃跑过的 BOSS 名与逃跑瞬间另一只 BOSS 的
	// 气血百分比（临潼关 31024「雷开 >90% 时击退殷破败」用）。
	FledNames     []string
	FleePeerHPPct int32
	// LastTurn 本场结束时的回合号（冰冻岐山 2102「8 回合内杀光小蜘蛛」用：
	// 单位阵亡回合号只在有 LastTurn 时才能判「这场总共打了多久」）。
	LastTurn int32
}

// EnemyFightStat 是战斗结束时一个敌方单位的统计快照。
type EnemyFightStat struct {
	ID          int32
	Name        string
	Protected   bool
	Dead        bool
	DeathTurn   int32
	Transformed bool
}

// enemyStats 采集本场全部敌方单位的结算快照（成就判定数据）。
func (fs *BattleState) enemyStats() []EnemyFightStat {
	if fs == nil {
		return nil
	}
	out := make([]EnemyFightStat, 0, len(fs.Enemies))
	for _, e := range fs.Enemies {
		if e == nil {
			continue
		}
		out = append(out, EnemyFightStat{
			ID: e.ID, Name: e.Name, Protected: e.Protected,
			Dead: e.HP <= 0, DeathTurn: e.DeathTurn, Transformed: e.Transformed,
		})
	}
	return out
}

// StartFight 单人开战包装（S3-3）：旧签名与帧序不变，内部委托 StartPartyFight。
func (svc *FightService) StartFight(sess *session, zhanmo bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	svc.StartPartyFight(sess, []int32{int32(sess.actor.State.UID)}, buildFightEnemies(zhanmo), FightOpts{Zhanmo: zhanmo})
}

// StartPartyFight 队伍战斗入口（S3-2..S3-4）：按 participants 顺序逐人建
// FightPlayer 与单位登记，slot0 保留旧站位（单人逐帧等价）；触发者排第一。
// 会话/存档缺失的成员跳过并告警，绝不 panic。
func (svc *FightService) StartPartyFight(leaderSess *session, participants []int32, enemies []*FightEnemy, opts FightOpts) *BattleState {
	if leaderSess == nil || leaderSess.actor == nil || leaderSess.actor.State == nil {
		return nil
	}
	st := leaderSess.actor.State
	uid := st.UID
	// 已在战斗中拒绝重复入场：session 指针可能因重登失效，battleReg 是权威。
	if fs := leaderSess.getBattle(); fs != nil && fs.Active && !fs.Finishing {
		log.Printf("fight: uid=%d 已在战斗中，拒绝重复入场", uid)
		return nil
	}
	if svc.IsInBattle(uid) {
		log.Printf("fight: uid=%d 已在战斗登记表中，拒绝重复入场", uid)
		return nil
	}

	fs := &BattleState{
		Active: true, Turn: 1,
		Mode: opts.Mode, Zhado: opts.Zhanmo, CopyID: opts.CopyID, CD: map[string]int32{}, AllDefendWin: opts.AllDefendWin,
		NewbieSlot:     opts.NewbieSlot,
		WanshouStage:   opts.WanshouStage,
		PendingCharges: map[int32]*CastPlan{},
		FinishDelay:    svc.FinishDelay,
		TickGapDelay:   svc.TickGap,
		DrawDoneWait:   svc.DrawDoneWait,
		Sessions:       map[uint32]*session{},
		Teams:          svc.Teams,
	}
	fs.WinMode = opts.WinMode
	fs.Phases = opts.Phases
	fs.AllyDamage = opts.AllyDamage
	fs.PanelDesc = opts.PanelDesc
	fs.ArrowDamage = opts.ArrowDamage
	if len(fs.Phases) > 0 {
		fs.PhaseDone = make([]bool, len(fs.Phases))
	}
	if opts.Mode == FightModeXuanGuan {
		fs.XuanGuanLevel = opts.Step
	}

	// 组队阵法：队伍阵法由队长设定（339 lineup），加成数值按队长在该阵上的
	// 等级（1..5）。无队伍/未选阵时 lineupID=0，后续全部走旧槽位表。
	lineupID, lineupLevel := svc.battleLineup(uid)

	// joining 保存每名参战者的玩家状态/会话/槽位，后续各阶段按同一顺序处理。
	// 站位优先按队伍阵法（队员 pos → 人k/宠k 阵眼号），阵眼缺失/冲突时退回
	// 旧槽位表；单人战斗 lineupID=0，与改造前逐帧等价。
	type joiningPlayer struct {
		fp         *FightPlayer
		sess       *session
		heroOrder  int32
		sumOrder   int32
		fabaoOrder int32
	}
	joining := make([]joiningPlayer, 0, len(participants))
	usedOrders := map[int32]bool{} // force=1 已占用的 62 站位（英雄+灵兽）
	for i, fid := range participants {
		playerUID := uint32(fid)
		sess := leaderSess
		if playerUID != uid {
			sess = svc.lookupSession(playerUID)
			if sess == nil || sess.actor == nil || sess.actor.State == nil {
				log.Printf("fight: 参战 uid=%d 无有效会话/存档，跳过", playerUID)
				continue
			}
		}
		pst := sess.actor.State
		// 参战即归队：把上一场逃跑/掉线遗留的「队伍暂离」复位。
		//
		// 真机 2026-12-14 11:26 录像实证：100003 在上一场（11:20）点了逃跑，
		// settleEscape→SetTempLeave(uid,true) 把它置为暂离；一分钟后它自己又发起
		// 下一场战斗，参战时状态没复位，而 activeParticipantUIDs 会按暂离直接过滤
		// → 本回合 66 里没有它的英雄和灵兽、它发的 325 全被判「不在本回合操作者
		// 列表」忽略。表现就是：队长本人全程不出手、界面钉在「第 1 回合」，队友
		// 那边正常推到第 5 回合。
		//
		// 能进 participants 的人必然在场并被拉进了战斗，暂离语义已经结束，
		// 这里统一拨回正常（战斗层不改队伍结构，只改状态位）。
		if svc.Teams != nil {
			svc.Teams.SetTempLeave(playerUID, false)
		}
		// 站位按「队伍头像位 pos」取，不按 participants 下标：队友发起战斗时
		// 发起者会排到 participants[0]，按下标分配会让它占掉 1P 的中间列。
		// 无队伍/查不到位（单人、测试构图）时退回下标，与改造前等价。
		seat := i
		if svc.Teams != nil {
			if pos, ok := svc.Teams.MemberPos(playerUID); ok {
				seat = int(pos)
			}
		}
		slot := fightSlotForIndex(seat)
		heroOrder := fightSlotHeroOrder(slot)
		sumOrder := fightSlotSummonOrder(slot)
		// 阵法就位：人k/宠k 阵眼号直接落位，标记 fixed 表示这一号来自阵眼表。
		heroFixed, sumFixed := false, false
		if lineupID != 0 && svc.Teams != nil {
			if pos, ok := svc.Teams.MemberPos(playerUID); ok {
				if o, ok := LineupSeatOrder(lineupID, false, pos); ok {
					heroOrder, heroFixed = o, true
				}
				if o, ok := LineupSeatOrder(lineupID, true, pos); ok {
					sumOrder, sumFixed = o, true
				}
			}
		}
		// 兜底只在「没从阵眼取到号」或「该号已被占」时启用。取号成功还硬走
		// pickFreeOrder 会把单位挪出阵眼，而 LineupEyes 记的是最终 order ——
		// 于是它站错格、还吃错阵眼的属性加成。
		if heroFixed && !usedOrders[heroOrder] {
			usedOrders[heroOrder] = true
		} else {
			heroOrder = pickFreeOrder(heroOrder, usedOrders)
		}
		// 没带灵兽的玩家不占「宠k」阵眼：否则空宠位会把队友的灵兽挤到兜底格。
		if pst.FightSummonID != 0 {
			if sumFixed && !usedOrders[sumOrder] {
				usedOrders[sumOrder] = true
			} else {
				sumOrder = pickFreeOrder(sumOrder, usedOrders)
			}
		}
		fabaoOrder := fightSlotFabaoOrder(slot)
		if lineupID != 0 {
			// 阵法站位占满 1..15，法宝改用 100+i 段位，避免 Ctx.FighterAt 与
			// 英雄/灵兽同格导致寻址二选一（64 不传站位，客户端无影响）。
			fabaoOrder = 100 + int32(i)
		}
		fp := &FightPlayer{
			UID: playerUID, St: pst, HeroFID: fid,
			Order:       heroOrder,
			SummonOrder: sumOrder,
			MaxHP:       clampInt32(int64(pst.HPMax)), HP: clampInt32(int64(pst.HPMax)),
			MaxMP: clampInt32(int64(pst.MPMax)), MP: clampInt32(int64(pst.MPMax)),
			GearHPMax: GearHPMaxBonus(pst), GearMPMax: GearMPMaxBonus(pst),
			BackScene: pst.SceneID, BackX: pst.PosX, BackY: pst.PosY,
			BattleCritAttrs: BattleCritEquipAttrs(pst),
		}
		fs.addPlayer(fp)
		fs.Participants = append(fs.Participants, fid)
		joining = append(joining, joiningPlayer{
			fp: fp, sess: sess,
			heroOrder: heroOrder, sumOrder: sumOrder, fabaoOrder: fabaoOrder,
		})
	}
	fs.LeaderUID = uid
	fs.Enemies = enemies

	// 单位登记（设计 §4.3）：先在 Ctx 里建齐全部单位，再赋 sess.battle，
	// 保证「battle 可见 ⇒ Ctx 就绪」不变量。顺序与旧单人口径一致：
	// Ctx → 各英雄 → 各灵兽/法宝 → 敌人 → SetSource。
	fs.Ctx = NewTurnCtx()
	for _, j := range joining {
		fp, pst := j.fp, j.fp.St
		fs.Ctx.RegisterAt(fp.HeroFID, UnitHero, 1, j.heroOrder)
		// §5.5：出战灵兽/法宝按存档 id 追加登记（灵兽站位取阵眼/旧槽位表，
		// 法宝在阵法下用 100+i 段位避开 1..15）。未出战（id=0）或实例缺失时
		// 不登记，避免幽灵单位进 66 列表。
		if su := fs.summonInstance(fp.UID, pst.FightSummonID); su != nil {
			// 登记口径统一到 registerSummonUnit（开战 / 玩家召唤 / 同仇敌忾
			// 375·385 三条路径共用，避免各自维护一份而漂移）。
			registerSummonUnit(fs, fp, su, j.sumOrder)
		}
		if fa := fs.fabaoInstance(fp.UID, pst.FightFabaoID); fa != nil {
			fid := fabaoFighterID(fp.UID, fa.FabaoID)
			fs.Ctx.RegisterAt(fid, UnitFabao, 1, j.fabaoOrder)
			fs.OpOwner[fid] = fp.UID
			fp.FabaoFID = fid
		}
	}
	// 阵眼占用表：只登记本场参战者（英雄 = 人k 眼，灵兽 = 宠k 眼），阵眼没人
	// 就不加成。加成按占用者存活动态生效（见 Attr）。
	if lineupID != 0 {
		fs.LineupID = lineupID
		fs.LineupLevel = lineupLevel
		fs.LineupEyes = map[int32]int32{}
		for _, j := range joining {
			fs.LineupEyes[j.heroOrder] = j.fp.HeroFID
			if p := fs.playerOfFID(j.fp.HeroFID); p != nil {
				for _, sFID := range p.SummonFIDs {
					if _, o, ok := fs.Ctx.PositionOf(sFID); ok && o == j.sumOrder {
						fs.LineupEyes[j.sumOrder] = sFID
						break
					}
				}
			}
		}
	}
	for _, e := range fs.Enemies {
		ut := UnitEnemy
		if e.Protected {
			ut = UnitProtected
		}
		fs.Ctx.RegisterAt(e.ID, ut, 2, e.Order)
		// 场景物件（冰冻岐山火堆）：登记成 object，emitDamage 命中即记账，
		// settleTurn 据此触发解封。普通编成不配 object，零开销。
		if e.Object {
			fs.Ctx.RegisterObject(e.ID)
		}
		// 无敌单位（白眼娘）：挂永久「无敌」状态，emitDamage 全免（含 DOT），
		// 客户端打上去只见 0 伤害；胜利只依赖清完全部分裂小怪。
		if e.Invincible {
			fs.Ctx.AddState(e.ID, &activeState{Key: "无敌"})
		}
		// 未解无敌（玲珑塔「遁龙桩在 → 木吒无敌」）：同样挂「无敌」，但由
		// spawnSplits 在桩死亡时摘掉，摘掉之前木吒照样要计入必须击杀（打不动而已）。
		if !e.Invincible && e.InvincibleWhile != "" {
			fs.Ctx.AddState(e.ID, &activeState{Key: "无敌"})
		}
	}
	// 注入实时状态源：attackHandler 经 TurnCtx 读 iAttack 与目标血量（设计 §4.2）
	fs.Ctx.SetSource(fs)

	// 逐人算被动技能/自动技/满血/触发（顺序与旧单人实现一致）。
	for _, j := range joining {
		fp, pst := j.fp, j.fp.St
		activeSkills := skillsForDepart(pst)
		registerPassivesAtStart(fs.Ctx, fp.HeroFID, activeSkills, pst.Attrs)
		// 服务端自动生效技（热血沸腾 +33% 上限、求诊常驻仰生）不上 67 面板。
		applyAutoStartSkills(fs, pst, activeSkills)
		// 开战满血：按最终上限（状态层 + 装备/心法）初始化当前血量与法力。
		if mx, ok := fs.unitMaxHP(fp.HeroFID); ok && mx > 0 {
			fp.HP = mx
		}
		if mx, ok := fs.unitMaxMP(fp.HeroFID); ok && mx > 0 {
			fp.MP = mx
		}
		// 玩家技能表里的 trigger 声明登记（风怒等）。
		registerPlayerTriggers(fs.Ctx, fp.HeroFID, activeSkills)
	}

	// Ctx 就绪后再绑 sess.battle 与会话表（每个队友都要绑定，否则队友的
	// 325/324 无处投递）。S2-B 的发包通道按 Sessions 表逐人下发。
	for _, j := range joining {
		j.sess.setBattle(fs)
		fs.bindSession(j.fp.UID, j.sess)
		svc.registerBattle(j.fp.UID, fs)
	}

	// 开战发包段（60/65/62/64/15/67/70/66/6/18/19/16）：复用 S2-B 按人改造
	// 后的 sendBattleOpenFrames，绝不退回到按 sess 单发。
	svc.sendBattleOpenFrames(fs, 0)
	// 开启第 1 回合操作者队列并武装 30s 超时定时器（设计 §4.4）
	fs.beginTurn()
	// 无极玄关：机制抽签/来源改名/开战喊话（普通战斗 Mode!=XuanGuan 时静默）。
	svc.XuanGuan().xuanGuanBattleStart(fs)
	// 编成开场喊话（设计 §13.2）：BOSS 与机制怪各揭第一句（「巡海夜叉在此！左护
	// 海魂，右随海魄，谁敢近前！」「这片海，是我的墨池。」）。只对配了 bubble 的
	// 单位发，普通战斗零开销。
	svc.fireBattleOpenBubbles(fs)
	// 战斗内任务追踪面板首刷（649）：进战就看到「李艮 100% · 左海魂封治疗，右
	// 海魄群伤」，玩家第一回合就知道该先处理谁。
	svc.refreshBattlePanel(fs)
	svc.armTurnFightTimer(leaderSess)
	// 整场超时兜底：回合级/连接级都失效时，至少有一处能强制收场。
	maxDur := svc.FightMaxDuration
	if maxDur <= 0 {
		maxDur = fightMaxDurationDefault
	}
	fs.armBattleTimer(maxDur, func() {
		if !fs.Active || fs.Finishing {
			return
		}
		log.Printf("fight: 整场超时强制收场 uid=%d turn=%d", uid, fs.Turn.Load())
		svc.FinishFight(fs, fs.anySession(), false)
	})
	log.Printf("fight: uid=%d 开战 zhanmo=%v 敌人=%d", uid, fs.Zhado, len(fs.Enemies))
	return fs
}
