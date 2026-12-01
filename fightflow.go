package fs2server

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"fs2server/fightbuilder"
)

// fightflow.go —— 战斗四入口（Python stub_login.py:2111-2500 简化移植）。
// 范围：开战 → 玩家 325 指令 → 回合结算（WireBuilder 命令流）→ 敌方反击 →
// 全灭 → 结束回城。技能伤害走 skills_data.json 公式 + EvalExpr。
// 灵兽/状态/DOT/三系专用效果属于 M5 延后项。

const (
	fightSelfOrder  = int32(8)
	fightEnemyBase  = int32(900001)
	fightEnemyHP    = int32(5000)
	fightEnemyATK   = int32(500)
	zhanmoFighterID = int32(299999)
)

// FightEnemy 是一只敌方战士。
type FightEnemy struct {
	ID    int32
	Name  string
	Shape int32
	HP    int32
	MaxHP int32
	MP    int32
	MaxMP int32
	Order int32
}

// BattleState 一场战斗的状态，挂在 session 上。
type BattleState struct {
	Active       bool
	Turn         int32
	Enemies      []*FightEnemy
	PlayerUID    uint32            // 玩家 fighter_id（UnitStateSource 区分玩家/怪）
	PlayerAttrs  map[string]uint64 // 玩家战斗属性（PlayerState.Attrs 实时引用，非拷贝）
	PlayerHP     int32
	PlayerMax    int32
	PlayerMP     int32
	PlayerMaxMP  int32
	PlayerSkills []uint32 // 玩家技能表（PlayerState.Skills 实时引用，skillHandler 校验用，T3.3）
	BackScene    int32
	BackX        int32
	BackY        int32
	Zhado        bool // 是否斩妖战斗
	Finishing    bool // 幂等：结束只发一次
	CD           map[string]int32
	Ctx          *TurnCtx // 回合上下文：单位表/Flags/Linger（设计 §4.1/§4.3）
}

// Attr 实现 UnitStateSource：玩家查 PlayerState.Attrs（实时引用），敌方暂无属性表
// （敌方伤害固定值，设计 §3.3）。
func (fs *BattleState) Attr(fighterID int32, key string) (uint64, bool) {
	if fs.PlayerAttrs == nil || fighterID != int32(fs.PlayerUID) {
		return 0, false
	}
	v, ok := fs.PlayerAttrs[key]
	return v, ok
}

// HPInfo 实现 UnitStateSource：玩家血量在 PlayerHP/PlayerMax，敌方在 Enemies。
// 血量由伤害流程就地维护（现有 HandleFightCmd/enemyTurn 直改字段），
// 源只读不做快照，保证 handler 结算前看到的始终是实时值。
func (fs *BattleState) HPInfo(fighterID int32) (int32, int32, bool) {
	if fighterID == int32(fs.PlayerUID) {
		return fs.PlayerHP, fs.PlayerMax, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.HP, e.MaxHP, true
		}
	}
	return 0, 0, false
}

// MPInfo 实现 UnitStateSource（T3.3）：玩家法力在 PlayerMP/PlayerMaxMP，
// 敌方在 Enemies（FightEnemy.MP/MaxMP，StartFight 下发 15 时同一来源）。
func (fs *BattleState) MPInfo(fighterID int32) (int32, int32, bool) {
	if fighterID == int32(fs.PlayerUID) {
		return fs.PlayerMP, fs.PlayerMaxMP, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.MP, e.MaxMP, true
		}
	}
	return 0, 0, false
}

// Attrs 实现 UnitStateSource（T3.3）：玩家整套属性表（实时引用），
// 公式求值 scope 需全量注入；敌方暂无属性表（敌方伤害固定值，设计 §3.3）。
func (fs *BattleState) Attrs(fighterID int32) (map[string]uint64, bool) {
	if fs.PlayerAttrs == nil || fighterID != int32(fs.PlayerUID) {
		return nil, false
	}
	return fs.PlayerAttrs, true
}

// SkillList 实现 UnitStateSource（T3.3）：玩家技能表（PlayerState.Skills 实时
// 引用，与 StartFight 67 技能列表下发同一集合）；敌方无技能表。
func (fs *BattleState) SkillList(fighterID int32) ([]uint32, bool) {
	if fighterID != int32(fs.PlayerUID) {
		return nil, false
	}
	return fs.PlayerSkills, true
}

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
// 幽灵单位。fighters 需按操作优先级排列（玩家在前，灵兽在后）。
func BuildFightOperatorCmd(fighters []int32) string {
	parts := make([]string, len(fighters)+1)
	parts[0] = "66"
	for i, f := range fighters {
		parts[i+1] = strconv.FormatInt(int64(f), 10)
	}
	return strings.Join(parts, ",")
}

// StartFight 开战（60/65/62/15/67/70/66/18/19/16）。
func (s *Server) StartFight(sess *session, zhanmo bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	fs := &BattleState{
		Active: true, Turn: 1,
		PlayerMax: int32(st.HPMax), PlayerHP: int32(st.HPMax),
		PlayerMaxMP: int32(st.MPMax), PlayerMP: int32(st.MPMax),
		BackScene: st.SceneID, BackX: st.PosX, BackY: st.PosY,
		Zhado: zhanmo, CD: map[string]int32{},
	}
	// 敌方阵容
	if zhanmo {
		fs.Enemies = []*FightEnemy{{ID: zhanmoFighterID, Name: "斩妖怪", Shape: 21001,
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2, Order: 13}}
	} else {
		slots := []int32{13, 8, 18, 12, 14, 7}
		names := []string{"刀客", "剑客", "道士", "和尚", "妖狐", "山贼"}
		shapes := []int32{24001, 24002, 24003, 24004, 24005, 24006}
		for i, order := range slots {
			fs.Enemies = append(fs.Enemies, &FightEnemy{
				ID: fightEnemyBase + int32(i), Name: names[i], Shape: shapes[i],
				HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
				Order: order,
			})
		}
	}
	// 单位登记（设计 §4.3）：62 添加战士时同步登记类型与站位，
	// skillHandler/敌方 AI 按单位类型路由（64 添加法宝属 M5，接口已备）。
	// 在赋给 sess.battle 之前完成，保证「battle 可见 ⇒ Ctx 就绪」不变量。
	// 站位口径与 62 下发一致：我方 force=1、敌方 force=2（FighterAt 寻址用）。
	fs.PlayerUID = st.UID
	fs.PlayerAttrs = st.Attrs
	fs.PlayerSkills = st.Skills // 实时引用：与 67 技能列表、skillHandler 校验同一集合（T3.3）
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(int32(st.UID), UnitHero, 1, fightSelfOrder)
	for _, e := range fs.Enemies {
		fs.Ctx.RegisterAt(e.ID, UnitEnemy, 2, e.Order)
	}
	// 注入实时状态源：attackHandler 经 TurnCtx 读 iAttack 与目标血量（设计 §4.2）
	fs.Ctx.SetSource(fs)
	sess.battle = fs

	// 60 开战
	s.sendPacket(sess, buildFightMsgString("60,1,1,1001,0,0,0", false))
	// 65 战斗目的：UTF-8（Python 专门踩过这个坑）
	goal := "击败所有刀客"
	if zhanmo {
		goal = "击杀斩妖怪"
	}
	s.sendPacket(sess, buildFightMsgString("65,"+goal, true))
	// 62 添加战士：自己 + 敌人
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
		st.UID, st.Name, fightSelfOrder, st.Icon), true))
	for _, e := range fs.Enemies {
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("62,%d,%s,2,%d,%d,",
			e.ID, e.Name, e.Order, e.Shape), true))
	}
	// 15 初始气血/法力（包在 7..8 里，因为 15 只在动作列表内生效）
	init := []fightbuilder.Cmd{{7, "1110101"}, {1}}
	addProps := func(id int32, hp, hpMax, mp, mpMax int32) {
		pct := int32(100)
		if hpMax > 0 {
			pct = hp * 100 / hpMax
		}
		mpPct := int32(100)
		if mpMax > 0 {
			mpPct = mp * 100 / mpMax
		}
		init = append(init,
			fightbuilder.Cmd{15, id, "iHpMax", hpMax},
			fightbuilder.Cmd{15, id, "iHp", hp},
			fightbuilder.Cmd{15, id, "iHpPercent", pct},
			fightbuilder.Cmd{15, id, "iMpMax", mpMax},
			fightbuilder.Cmd{15, id, "iMp", mp},
			fightbuilder.Cmd{15, id, "iMpPercent", mpPct},
		)
	}
	addProps(int32(st.UID), fs.PlayerHP, fs.PlayerMax, fs.PlayerMP, fs.PlayerMaxMP)
	for _, e := range fs.Enemies {
		addProps(e.ID, e.HP, e.MaxHP, e.MP, e.MaxMP)
	}
	init = append(init, fightbuilder.Cmd{2}, fightbuilder.Cmd{8})
	s.sendPacket(sess, BuildFightMsg(init, false))
	// 67/70/66 技能与操作面板（严格对齐 stub_login.py:2490-2537）：
	//   67 = [67, uid, skillId...] —— 第二个字段必须是 uid
	//   70 = [70, uid, "attack","skill",...] —— 必须是英文操作名，
	//        客户端拿它查本地文本；发技能 id 会显示 ???（真机踩过）
	//   66 = [66, uid] —— 可操作列表（本版本无灵兽，操作者只有玩家）；
	//        准备完毕是独立命令 6，曾误拼成 "66,uid,6,uid"，6 会被客户端
	//        当成 fighter_id=6 的幽灵单位
	skillIDs := []string{}
	for _, sid := range st.Skills {
		skillIDs = append(skillIDs, strconv.FormatUint(uint64(sid), 10))
	}
	if len(skillIDs) > 0 {
		s.sendPacket(sess, buildFightMsgString("67,"+strconv.FormatUint(uint64(st.UID), 10)+","+
			strings.Join(skillIDs, ","), false))
	}
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf(
		"70,%d,attack,skill,defense,item,auto,escape,hold,summon,fabao,catch", st.UID), false))
	s.sendPacket(sess, buildFightMsgString(BuildFightOperatorCmd([]int32{int32(st.UID)}), false))
	// 6 准备完毕：独立命令（stub_login.py 同款），不属于 66 的 fighter_id 列表
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("6,%d", st.UID), false))
	// 18 当前回合 + 19 回合开始 + 16 等待指令（整回合 19 只发一次）
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn), false))
	s.sendPacket(sess, buildFightMsgString("19", false))
	s.sendPacket(sess, buildFightMsgString("16,60", false))
	log.Printf("fight: uid=%d 开战 zhanmo=%v 敌人=%d", st.UID, zhanmo, len(fs.Enemies))
}

// HandleFightCmd 处理 pid=325 战斗指令。
// 设计 §3.1：payload = [i32 op_id][str cmd][str skill_id][str force][str order]，
// 由 parseFightCmd 严格解析；畸形包/白名单外命令一律忽略（静默 return）。
// 分支语义（attack/skill/defense/escape）属 T3.x，本版接线只把解析出的
// SkillID/Order 传入现有伤害流程。
func (s *Server) HandleFightCmd(sess *session, payload []byte) {
	if sess == nil || sess.battle == nil || !sess.battle.Active {
		return
	}
	fs := sess.battle
	if fs.Finishing {
		return
	}
	cmd, ok := parseFightCmd(payload)
	if !ok {
		// 契约（fightcmd.go / 设计 §3.1）：畸形包与白名单外命令由调用侧忽略并日志
		log.Printf("fight: 325 指令解析失败忽略 uid=%d len=%d", sess.actor.State.UID, len(payload))
		return
	}
	skillID := cmd.SkillID
	targetOrder := cmd.Order
	// 13 是首槽怪的 order（槽位表见 StartFight）：defense/hold 等不带目标的
	// 指令 order 缺省为 0 时，兜底打首槽
	if targetOrder == 0 {
		targetOrder = 13
	}
	var target *FightEnemy
	for _, e := range fs.Enemies {
		if e.Order == targetOrder && e.HP > 0 {
			target = e
			break
		}
	}
	if target == nil {
		for _, e := range fs.Enemies {
			if e.HP > 0 {
				target = e
				break
			}
		}
	}
	if target == nil {
		return
	}

	// 用 WireBuilder 组一次施法命令流
	b := fightbuilder.NewWireBuilder(int32(sess.actor.State.UID), skillID)
	_ = b.Cast([]int32{target.ID}, 2, target.Order)
	dmg := s.calcDamage(sess, skillID)
	target.HP -= dmg
	b.Damage(target.ID, -dmg, "hp", false, true)
	pct := int32(100)
	if target.MaxHP > 0 && target.HP > 0 {
		// TODO(T4.2)：hp*100 与 attackHandler 同款 int32 回绕风险（hp 上界 MaxHP，
		// >~2.1×10⁷ 时溢出）；修不修旧路径由 T4.2 统一决定，先标注
		pct = target.HP * 100 / target.MaxHP
	}
	if target.HP <= 0 {
		pct = 0
	}
	b.Percent(target.ID, "iHpPercent", pct)
	if target.HP <= 0 {
		_ = b.Die(target.ID)
	}
	// 20 只在玩家动作包末尾发一次
	cmds, err := b.Build(true)
	if err != nil {
		log.Printf("fight: WireBuilder 失败: %v", err)
		return
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		log.Printf("fight: 序列守卫失败: %v", err)
		return
	}
	s.sendPacket(sess, BuildFightMsg(cmds, false))

	// 全灭检查
	alive := 0
	for _, e := range fs.Enemies {
		if e.HP > 0 {
			alive++
		}
	}
	if alive == 0 {
		s.FinishFight(sess, true) // 敌方全灭 = 胜利收场
		return
	}
	// 逃跑最小接线（T3.4）：escapeHandler 置 FlagEscapeRequested，读到即收场——
	// 逃跑成功直接 FinishFight(false)（不记斩妖，设计 §3.2/§3.4），不再进行敌方
	// 反击（Python stub 同口径：escape → 直接结束战斗）。HandleFightCmd 接入
	// handler 注册表后此检查移入 T4.2 回合引擎结算。当前生产路径（HandleFightCmd
	// 的现有 damage 流程）未接入注册表，置标志侧由 T4.2 接管，本消费端暂由
	// 集成测试手动置标志验证。
	if fs.Ctx != nil && fs.Ctx.HasFlag(int32(fs.PlayerUID), FlagEscapeRequested) {
		s.FinishFight(sess, false)
		return
	}
	// 敌方反击（简化：每只活怪打玩家一次，20 不重复发）
	s.enemyTurn(sess)
	// 防御免伤标志回合收尾清除（设计 §3.2"回合收尾清除"，与回合推进同点；
	// T4.2 回合引擎接管后同口径，防减伤常驻）
	if fs.Ctx != nil {
		fs.Ctx.ClearFlag(int32(fs.PlayerUID), FlagDefending)
	}
	// 下一回合
	fs.Turn++
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn), false))
	s.sendPacket(sess, buildFightMsgString("19", false))
	s.sendPacket(sess, buildFightMsgString("16,60", false))
}

// enemyTurn 敌方反击（不发 19/20，避免 CD/状态减倍）。
// 玩家带 FlagDefending（defenseHandler 置，设计 §3.2）时敌方总伤害减半。
func (s *Server) enemyTurn(sess *session) {
	fs := sess.battle
	total := int32(0)
	for _, e := range fs.Enemies {
		if e.HP > 0 {
			total += fightEnemyATK
		}
	}
	if total == 0 {
		return
	}
	if fs.Ctx != nil && fs.Ctx.HasFlag(int32(fs.PlayerUID), FlagDefending) {
		total /= 2
	}
	fs.PlayerHP -= total
	pct := int32(0)
	if fs.PlayerMax > 0 && fs.PlayerHP > 0 {
		pct = fs.PlayerHP * 100 / fs.PlayerMax
	}
	b := fightbuilder.NewWireBuilder(fightEnemyBase, "1110101")
	_ = b.Cast([]int32{int32(sess.actor.State.UID)}, 1, fightSelfOrder)
	b.Damage(int32(sess.actor.State.UID), -total, "hp", false, true)
	b.Percent(int32(sess.actor.State.UID), "iHpPercent", pct)
	cmds, err := b.Build(false) // 敌方不发 20
	if err == nil {
		s.sendPacket(sess, BuildFightMsg(cmds, false))
	}
}

// FinishFight 结束战斗（胜利/失败/逃跑三路径统一收场，设计 §3.4）：
// 只发"战斗立即结束"(UTF-8)，不发 61（互斥，Python 踩坑：_really_end 二次执行崩客户端）；
// 回满血蓝、回原场景；win=true 仅在敌方全灭时传入，斩妖计数只记胜利（设计 §3.2：逃跑不记）。
func (s *Server) FinishFight(sess *session, win bool) {
	fs := sess.battle
	if fs == nil || fs.Finishing {
		return
	}
	fs.Finishing = true
	fs.Active = false
	s.sendPacket(sess, buildFightMsgString("战斗立即结束", true))
	// 回满血蓝 + 回场景
	st := sess.actor.State
	st.HPMax = uint32(fs.PlayerMax)
	st.HP = uint32(fs.PlayerMax)
	st.MPMax = uint32(fs.PlayerMaxMP)
	st.MP = uint32(fs.PlayerMaxMP)
	st.SceneID, st.PosX, st.PosY = fs.BackScene, fs.BackX, fs.BackY
	go func() {
		time.Sleep(1500 * time.Millisecond)
		s.sendPacket(sess, BuildEnterScene(fs.BackScene, fs.BackX*16, fs.BackY*16))
		s.pushSceneNPCs(sess, fs.BackScene)
	}()
	// 斩妖计数：仅胜利（逃跑/失败不记，设计 §3.2）
	if win && fs.Zhado {
		st.ZhanmoKills++
		log.Printf("fight: uid=%d 斩妖击杀 %d/%d", st.UID, st.ZhanmoKills, st.ZhanmoNeed)
	}
	log.Printf("fight: uid=%d 战斗结束回城 scene=%d", st.UID, fs.BackScene)
}

// calcDamage 用 skills_data.json 的公式算伤害（含 iGrade 注入）。
func (s *Server) calcDamage(sess *session, skillID string) int32 {
	data, err := LoadSkillData()
	if err != nil {
		return 100
	}
	expr := data.DamageFormula(skillID)
	if expr == "" {
		return 100
	}
	info := data.ByID[skillID]
	scope := map[string]uint64{}
	if info != nil {
		for k, v := range sess.actor.State.Attrs {
			scope[k] = v
		}
		grade := info.Grade
		if grade == 0 && len(skillID) >= 2 {
			grade, _ = strconv.Atoi(skillID[len(skillID)-2:])
		}
		scope["iGrade"] = uint64(grade)
	}
	v, err := EvalExpr(expr, scope)
	if err != nil || v == 0 {
		return 100
	}
	if v > 1000000 {
		v = 1000000
	}
	return int32(v)
}
