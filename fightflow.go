package fs2server

import (
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fs2server/fightbuilder"
)

// fightflow.go —— 战斗四入口（Python stub_login.py:2111-2500 简化移植）。
// 范围：开战 → 玩家 325 指令 → 回合结算（WireBuilder 命令流）→ 敌方反击 →
// 全灭 → 结束回城。技能伤害走 skills_data.json 公式 + EvalExpr。
// 出战灵兽/法宝的单位登记与属性源见 §5.5；状态/DOT/三系专用效果仍属 M5 延后项。

const (
	fightSelfOrder = int32(8)
	// 站位对齐 Python 权威口径（stub_login.py:2495-2545，录像 62 帧实测）：
	// delta_x=(order-1)%5, delta_y=floor((order-1)/5)，玩家 order=8 → 格(2,1)；
	// FIGHT_PET_ORDER=3 → 格(2,0)，正是玩家正前方一格（录像 `62,10000103,宠物,1,3,...`）。
	// 旧值 10 是 Go 自造槽位，宠物被排到后排，真机表现为站位不对。
	fightSummonOrder = int32(3)
	// 法宝无 Python 参考：取相邻前排空位 order=4 → 格(3,0)，force=1 阵型内，
	// 与玩家 8 / 宠物 3 不冲突。RegisterAt / 62 / FighterAt / 66 全用同一常量。
	fightFabaoOrder = int32(4)
	// 法宝实例没有 HP/MP 字段：给 1/1 让 15 初始气血帧可下发，存活判定不误伤。
	fightFabaoHP    = int32(1)
	fightEnemyBase  = int32(900001)
	fightEnemyHP    = int32(5000)
	fightEnemyATK   = int32(500)
	zhanmoFighterID = int32(299999)
	// fabaoFighterIDOffset 法宝战斗 fighter_id 编码偏移（T7 C3）：默认档灵兽
	// 与法宝实例 id 都是 1，直接拿实例 id 登记会互相覆盖 units/positions，
	// 属性源先查 summonByID 还会把法宝读成灵兽（HP=0）。法宝统一用
	// offset+实例 id 作为战斗 id：Ctx 登记/62/15/66/325 全用编码值，状态源
	// 按偏移反解回实例 id；客户端 op 来自 66 列表天然一致，S2C fabao_setfight
	// 传的仍是实例 id 不受影响。玩家 uid/怪 id 均远小于偏移，不冲突。
	fabaoFighterIDOffset int32 = 1000000
)

// fabaoFighterID 把法宝实例 id 编码成战斗 fighter_id。
func fabaoFighterID(instanceID uint32) int32 {
	return fabaoFighterIDOffset + int32(instanceID)
}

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
	// PlayerState 实时引用：UnitStateSource 查询灵兽/法宝实例属性与技能表的入口
	// （StartFight 赋值；nil 时退化为仅玩家/敌方，兼容手工构造 BattleState 的测试）。
	PlayerState *PlayerState

	// stat_mod 属性叠加层（#61，设计 §6.5）：灵兽登记时一次性结算的被动属性
	// 增减（怒目/狂怒等暴击类），Attr/Attrs 查询时叠加（可能为负，钳 0 下限）。
	SummonAttrMods map[int32]map[string]int64

	// 战斗中途上场灵兽（#62 同仇敌忾替补）：SummonID → 实例指针（直挂
	// PlayerState.Summons 元素，血量改动随存档实时持久化）。开战出战灵兽
	// 不进本表（summonInstance 走 PlayerState 扫描），本表只补查表层。
	Summons map[int32]*SummonInstance

	// PendingCharges 本回合待释放的蓄力计划（设计块 B，key = 施法者 fighter_id）：
	// 蓄力技的指令在施放阶段只发姿势组（50,self,xuli 状态特效），释放组缓存到
	// 这里；settleTurn 在敌方行动之后按蓄力单位**速度降序**逐个 castPlan 释放，
	// 释放前按当前 hp 剥掉已阵亡目标的行（基线 _charge_drop_dead_targets 同款）。
	// 每回合结算末尾必清空——跨回合残留会让上一回合的蓄力技在下一回合凭空打出。
	PendingCharges map[int32]*CastPlan

	// —— 操作者队列（设计 §4.4，T4.1）——
	TurnTimeout     time.Duration      // 操作者收集超时阈值（<=0 用 fightTurnTimeoutDefault；测试注入短阈值）
	TurnMu          sync.Mutex         // 队列状态锁（325 收包与超时定时器双 goroutine）
	TurnOps         []int32            // 本回合待收集操作者（66 顺序：玩家先、灵兽后）；nil=结算中/已取走
	TurnCmds        map[int32]FightCmd // 已缓存指令 op -> cmd
	TurnTimer       *time.Timer        // 超时定时器（超时者按 defense 兜底）
	TurnSeq         uint64             // 定时器世代号：arm/stop 递增使旧回调失效（防链式续 timer 漏停）
	TurnTimerKilled bool               // 定时器终止旗标：置位后 arm 不再武装（测试收尾断链用）
	TurnFinishSent  bool               // 本回合 20 关桶哨兵：settleTurn 发 20 前置位，beginTurn 复位。
	// 每回合至多一条 20 由构造保证——客户端每条 20 都会战斗回合数 +1 且全部
	// 状态角标/CD 本地 -1，双发即"右上角回合数跳号 + 持续技能提前到期"
	// （Python 基线 _fight_20_seen 哨兵同款防御，stub_login.py:6671 实证案例）。

	// FinishDelay 收场演绎等待（2026-12-02 对齐基线 _finish_fight sleep 4.0）：
	// 发「战斗立即结束」前等死亡/倒地动画播完（约 3~4s）——旧实现同步立即发，
	// 客户端 _really_end 直接终止演绎队列，"还没演绎回合动作就退出战斗"。
	// <=0 用 fightFinishDelayDefault；测试注入短阈值避免真等。
	FinishDelay time.Duration

	// DrawDoneTurn/NextTurnPending/NextTurnTimer：下一回合 324 门控（2026-12-02
	// 跳回合终修）。客户端契约（fight.lua.dec:570-590）：演绎队列执行到桶尾
	// normal_cmd_end 时**先发 324（rpc_server_draw_done，rpc.cfg:1887）再
	// prepare_next_turn(+1)**；而 18,N 由协议层 parse 时立即硬设 set_cur_turn。
	// 固定 sleep（基线 0.9+0.4s 配方）只是近似——动画长短不定，长动画回合
	// 队列 +1 晚于 18,N 到达，显示仍偏 +1（20:36 版本实测仍跳）。本字段组把
	// 推进改为事件驱动：settleTurn 发完 20/42/tick 后挂起 NextTurnPending，
	// 收到 324（HandleDrawDone → DrawDoneTurn=N）才发 66/18/19/16/6；324 丢失
	// 由 NextTurnTimer 超时兜底。DrawDoneTurn 由 TurnMu 保护。
	DrawDoneTurn      int32         // 客户端最后确认演绎完毕的回合号（324 到达时 = fs.Turn，供日志/排障）
	LastBoutEndTurn   int32         // 最近一条 20 关桶所对应的回合号（sendBoutEndOnce 记账；324 归属判定用）
	PendingFor        int32         // 挂起等待 324 的回合号（settleTurn 设置；beginNextTurn 的 armedFor 用它，迟到 324 不会重复推进）
	DrawDoneEarly     bool          // 324 在 settleTurn 之前到达（客户端队列短于 TickGap）：结算后立即消费
	IgnoreOneDrawDone bool          // 超时兜底推进后置位：丢弃紧邻的迟到 324（它不是新回合的完成信号）
	NextTurnPending   bool          // 已结算待推进旗标（take-once：324/超时先到者推进）
	NextTurnTimer     *time.Timer   // 324 超时兜底定时器（FinishFight 时 Stop）
	DrawDoneWait      time.Duration // 等 324 的兜底超时；<=0 用 fightDrawDoneWaitDefault

	// 回合尾节奏缓冲（对齐基线 _fight_round_tail sleep(0.9)）：42 之后、DOT
	// tick 之前给客户端留出接收/排队本回合动作流的时间（tick 行排在客户端
	// 队列 normal_cmd_end 之后，时序与基线一致）。下一回合推进已由 324 门控
	// 接管（见 DrawDoneTurn 注释），0.4s 固定缓冲废除。
	TickGapDelay time.Duration // 敌方结算/42 之后、DOT tick 之前（基线 0.9s）
}

// 回合尾节奏默认值（stub_login.py _fight_round_tail：sleep(0.9) 后 _xk_tick）。
const fightTickGapDefault = 900 * time.Millisecond

// fightDrawDoneWaitDefault 等客户端 324 的兜底超时：正常情况客户端队列演完
// 即发（动画 1~5s，多目标 DOT 长回合可能到 15s+）；8s 会在大动画回合提前兜底
// 推进，玩家看到"18,N 之后立刻 18,N+1"跳回合。放到 30s，只兜底真丢失。
const fightDrawDoneWaitDefault = 30 * time.Second

// fightFinishDelayDefault 收场演绎等待默认值（stub_login.py:2130 基线口径：
// "几个怪一起倒地时动画还没结束就被战斗立即结束打断，看着像瞬移回城，给 4 秒"）。
const fightFinishDelayDefault = 4 * time.Second

// summonInstance / fabaoInstance 按实例 id 在 PlayerState 里查实例（设计 §5.5）。
// 返回的是切片内元素指针，结算引擎 applyPlan 对血量的就地写回对状态源实时可见
// （灵兽真掉血，且与 S2C 406 发的实例 HP 一致）。
func (fs *BattleState) summonInstance(instanceID uint32) *SummonInstance {
	if fs.PlayerState == nil || instanceID == 0 {
		return nil
	}
	for i := range fs.PlayerState.Summons {
		if fs.PlayerState.Summons[i].SummonID == instanceID {
			return &fs.PlayerState.Summons[i]
		}
	}
	return nil
}

func (fs *BattleState) fabaoInstance(instanceID uint32) *FabaoInstance {
	if fs.PlayerState == nil || instanceID == 0 {
		return nil
	}
	for i := range fs.PlayerState.FabaoList {
		if fs.PlayerState.FabaoList[i].FabaoID == instanceID {
			return &fs.PlayerState.FabaoList[i]
		}
	}
	return nil
}

// summonByID / fabaoByID 由战斗 fighter_id 反解实例：灵兽直接用实例 id，
// 法宝按 fabaoFighterIDOffset 偏移反解（T7 C3）。两段编码空间必须互斥，
// 否则 id=1 的默认法宝会被当成灵兽读到 0 血。
func (fs *BattleState) summonByID(fighterID int32) *SummonInstance {
	if fighterID <= 0 || fighterID >= fabaoFighterIDOffset {
		return nil
	}
	if s, ok := fs.Summons[fighterID]; ok && s != nil {
		return s
	}
	return fs.summonInstance(uint32(fighterID))
}

func (fs *BattleState) fabaoByID(fighterID int32) *FabaoInstance {
	if fighterID <= fabaoFighterIDOffset {
		return nil
	}
	return fs.fabaoInstance(uint32(fighterID - fabaoFighterIDOffset))
}

// summonAttrs 把灵兽实例的五维/五行/血蓝映射成战斗属性键（设计 §5.5：
// "实例五维映射到 iAttack/iDefence/iSpeed/iQianghuo/..."，与 skills_data.json
// 宠物技能公式引用的键名同源，不新造公式）。
func summonAttrs(s *SummonInstance) map[string]uint64 {
	return map[string]uint64{
		"iAttack":    uint64(s.Att),
		"iDefence":   uint64(s.Def),
		"iSpeed":     uint64(s.Spe),
		"iQiangdi":   uint64(s.QiangDi),
		"iQiangshui": uint64(s.QiangShui),
		"iQiangfeng": uint64(s.QiangFeng),
		"iQianghuo":  uint64(s.QiangHuo),
		"iKangdi":    uint64(s.KangDi),
		"iKangshui":  uint64(s.KangShui),
		"iKangfeng":  uint64(s.KangFeng),
		"iKanghuo":   uint64(s.KangHuo),
		"iHp":        uint64(s.HP),
		"iHpMax":     uint64(s.MaxHP),
		"iMp":        uint64(s.MP),
		"iMpMax":     uint64(s.MaxMP),
		"iJingjie":   uint64(s.Jingjie),
		"iGrade":     uint64(s.Level),
		// 暴击等级（设计 §6.5）：存档字段首次带进战斗；率在引擎内由
		// BaojiRate 换算（fightcrit.go），程度由 stat_mod/buff 注入（缺省 0）。
		"iWuliBaoji":  uint64(s.PhyBaoji),
		"iFashuBaoji": uint64(s.MagicBaoji),
	}
}

// fabaoPropNames 是 fabao_prop_rule.lua.dec 的 map_id2name（1 起）中与战斗
// 公式相关的子集：1=iAttack 2=iQiangfeng 3=iQiangshui 4=iQiangdi 5=iQianghuo
// 6=iDefence 7=iAgile 8=iSpeed 41=iGrade 42=iJingjie。法宝 Props 用 int32 键
// 存这些属性，转成公式变量名后与 skills_data.json 的 kind=fabao 公式对齐。
var fabaoPropNames = map[int32]string{
	1: "iAttack", 2: "iQiangfeng", 3: "iQiangshui", 4: "iQiangdi", 5: "iQianghuo",
	6: "iDefence", 7: "iAgile", 8: "iSpeed", 41: "iGrade", 42: "iJingjie",
}

// fabaoSkillIDs 由 info_fabao_config 的 skill1..skill4 口径推导：resid 340NN
// 对应 181NN0{1..4}。已核对 embed/info/info_fabao_config.lua.dec 的
// [104] skill1..4=1810401..1810404 与推导一致（设计 §3 约束 6：配置表不硬编码）。
// 当前 Go 侧没有该表的加载器——LoadFightTables 只加载 client_skill/fight_status
// 的导出 JSON，lua.dec 未导出；故保留按 TypeID 推导，待加载器接入后
// 改为读配置表。#73 修复：TypeID 范围 101..110（旧 101..109 漏 110 招妖幡
// skill1..4=1811001..1811004——info_fabao_config 实测全部 TypeID 共 101..110）。
func fabaoSkillIDs(typeID uint32) []uint32 {
	if typeID < 101 || typeID > 110 {
		return nil
	}
	base := (typeID-100)*100 + 1810000
	return []uint32{base + 1, base + 2, base + 3, base + 4}
}

// fabaoResid 把配置 id 映射成客户端形象资源 id（62 帧 shape）。
// 来源：embed/info/info_fabao_config.lua.dec 实测 [101].resid=34001、[104].resid=34004、
// [109].resid=34009 —— 即 101..109 → 34001..34009（resid = 34000 + typeID - 100）。
// 旧实现直接把 TypeID=101 当 shape，客户端按 101 找形象资源失败 → "战斗没法宝"。
// 1..9 口径也兼容（存档若只存序号则 resid = 34000 + typeID）。
// 当前按公式推导，待配置表加载器接入后改为查表（同 fabaoSkillIDs）。
func fabaoResid(typeID uint32) int32 {
	switch {
	case typeID >= 101:
		return int32(34000 + typeID - 100)
	case typeID >= 1:
		return int32(34000 + typeID)
	default:
		return 0
	}
}

// fabaoAttrs 把法宝 Props 的 int32 属性键转成公式变量名（设计 §5.5）。
// Props 为空时返回全零表——handler 的效果闸会把 0 伤害明确拒绝，不静默放行。
func fabaoAttrs(f *FabaoInstance) map[string]uint64 {
	m := map[string]uint64{}
	if f != nil {
		for k, v := range f.Props {
			name, ok := fabaoPropNames[k]
			if !ok {
				continue
			}
			if v > 0 {
				m[name] = uint64(v)
			} else {
				m[name] = 0
			}
		}
	}
	// iAgile/iSpeed 双写：配置里两键都可能出现，公式按引用名取值。
	if m["iSpeed"] == 0 {
		m["iSpeed"] = m["iAgile"]
	}
	if m["iAgile"] == 0 {
		m["iAgile"] = m["iSpeed"]
	}
	return m
}

// enemyByID 按 fighter_id 查敌方单位（HPInfo/MPInfo/Attr 同源遍历口径）。
func (fs *BattleState) enemyByID(fighterID int32) *FightEnemy {
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e
		}
	}
	return nil
}

// enemyAttrs 敌方单位的可查属性。敌方无独立属性表（设计 §3.3，敌方伤害固定值），
// 唯一可用的是站位号 Order —— StartFight 的 slots 表 {13,8,18,12,14,7} 是**非顺序
// 分布**，即设计者给敌方单位的排序键。把 Order 当 iSpeed 供 `sort by speed` 使用，
// 否则全部 key=0 并列、按站位号升序兜底（fighttargets.go:525），风寒/星落的
// 「敌方速度最高 4」会退化成「站位号最小 4」，与 desc 相反。
func enemyAttrs(e *FightEnemy) map[string]uint64 {
	return map[string]uint64{"iSpeed": uint64(e.Order)}
}

// Attr 实现 UnitStateSource：玩家查 PlayerState.Attrs（实时引用）；灵兽查实例
// 五维/五行映射；法宝查 Props 映射；敌方查 enemyAttrs（仅 iSpeed，见其注释）。
// 状态属性层（风怒 iQiangfeng 增量等，设计块 G 第 3 点）统一在 baseAttr 之上叠加。
func (fs *BattleState) Attr(fighterID int32, key string) (uint64, bool) {
	v, ok := fs.baseAttr(fighterID, key)
	if !ok {
		return 0, false
	}
	return fs.applyStateAttr(fighterID, key, v), true
}

// baseAttr 单位自身属性源（不含状态层叠加）：玩家实时属性表 / 灵兽实例映射
// （含 stat_mod 叠加）/ 法宝 Props / 敌方站位号。
func (fs *BattleState) baseAttr(fighterID int32, key string) (uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		v, ok := summonAttrs(s)[key]
		if ok {
			v = fs.applyAttrMod(fighterID, key, v)
		}
		return v, ok
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		v, ok := fabaoAttrs(f)[key]
		return v, ok
	}
	if e := fs.enemyByID(fighterID); e != nil {
		v, ok := enemyAttrs(e)[key]
		return v, ok
	}
	if fs.PlayerAttrs == nil || fighterID != int32(fs.PlayerUID) {
		return 0, false
	}
	v, ok := fs.PlayerAttrs[key]
	return v, ok
}

// applyStateAttr 把状态携带的属性增量叠加到基础值（activeState.Attrs 同键累加，
// 见 TurnCtx.StateAttrMods）：风怒用 value_formula 写 iQiangfeng，此前只挂在
// 状态表上、公式 scope 取不到（设计块 G"属性生效点缺"）。增量可负（降攻类
// debuff），钳 0 下限与 applyAttrMod 同口径。
func (fs *BattleState) applyStateAttr(fighterID int32, key string, v uint64) uint64 {
	if fs.Ctx == nil {
		return v
	}
	mods := fs.Ctx.StateAttrMods(fighterID)
	if len(mods) == 0 {
		return v
	}
	d, ok := mods[key]
	if !ok || d == 0 {
		return v
	}
	nv := int64(v) + d
	if nv < 0 {
		nv = 0
	}
	return uint64(nv)
}

// HPInfo 实现 UnitStateSource：玩家在 PlayerHP/PlayerMax，灵兽在 SummonInstance，
// 法宝在固定 1/1（无血量字段），敌方在 Enemies。血量由结算引擎就地维护
// （fightturn.go applyPlan 直改字段），源只读不做快照，保证 handler 结算前
// 看到的始终是实时值。
func (fs *BattleState) HPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		return int32(s.HP), int32(s.MaxHP), true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		_ = f
		return fightFabaoHP, fightFabaoHP, true
	}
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

// MPInfo 实现 UnitStateSource（T3.3）：玩家在 PlayerMP/PlayerMaxMP，灵兽在
// SummonInstance，法宝无法力概念（0/0，零耗蓝技能不查此源），敌方在 Enemies
// （StartFight 下发 15 时同一来源）。
func (fs *BattleState) MPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		return int32(s.MP), int32(s.MaxMP), true
	}
	if fs.fabaoByID(fighterID) != nil {
		return 0, 0, true
	}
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

// Attrs 实现 UnitStateSource（T3.3 + §5.5）：玩家整套属性表（实时引用），
// 灵兽/法宝按实例字段映射，公式求值 scope 需全量注入；敌方取 enemyAttrs
// （仅 iSpeed=站位号，敌方无独立属性表，设计 §3.3）。
// 状态属性层与 Attr 同口径叠加：有增量时返回**拷贝**（PlayerAttrs 是存档实时
// 引用，绝不能把风怒的 iQiangfeng 增量写回存档——战斗结束会永久涨属性）。
func (fs *BattleState) Attrs(fighterID int32) (map[string]uint64, bool) {
	base, ok := fs.baseAttrs(fighterID)
	if !ok {
		return nil, false
	}
	if fs.Ctx == nil {
		return base, true
	}
	mods := fs.Ctx.StateAttrMods(fighterID)
	if len(mods) == 0 {
		return base, true
	}
	out := make(map[string]uint64, len(base)+len(mods))
	for k, v := range base {
		out[k] = v
	}
	for k, d := range mods {
		nv := int64(out[k]) + d
		if nv < 0 {
			nv = 0
		}
		out[k] = uint64(nv)
	}
	return out, true
}

// baseAttrs 单位自身属性表（不含状态层叠加）。
func (fs *BattleState) baseAttrs(fighterID int32) (map[string]uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		attrs := summonAttrs(s)
		for k := range attrs {
			attrs[k] = fs.applyAttrMod(fighterID, k, attrs[k])
		}
		return attrs, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoAttrs(f), true
	}
	if e := fs.enemyByID(fighterID); e != nil {
		return enemyAttrs(e), true
	}
	if fs.PlayerAttrs == nil || fighterID != int32(fs.PlayerUID) {
		return nil, false
	}
	return fs.PlayerAttrs, true
}

// SkillList 实现 UnitStateSource（T3.3 + §5.5）：玩家技能表（PlayerState.Skills
// 实时引用，与 67 下发同一集合）；灵兽用 SummonInstance.Skills（字符串转 uint32，
// 非数字跳过）；法宝用 info_fabao_config 的 skill1..4（fabaoSkillIDs）；敌方无技能表。
// 技能公式仍从 skills_data.json 同一张表取（按 Kind 区分），不另建技能目录。
func (fs *BattleState) SkillList(fighterID int32) ([]uint32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		ids := make([]uint32, 0, len(s.Skills))
		for _, raw := range s.Skills {
			v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
			if err != nil || v == 0 {
				continue
			}
			ids = append(ids, uint32(v))
		}
		return ids, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoSkillIDs(f.TypeID), true
	}
	if fighterID != int32(fs.PlayerUID) {
		return nil, false
	}
	return fs.PlayerSkills, true
}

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

	data, err := LoadSkillData()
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

	blocked := func(sid uint32, info *SkillData) bool {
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

// skillIDString 供 LoadSkillData.ByID 查表的 7 位定宽 id（导出表键同款）。
func skillIDString(sid uint32) string {
	return fmt.Sprintf("%07d", sid)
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
		PendingCharges: map[int32]*CastPlan{},
		FinishDelay:    s.FinishDelay,
		TickGapDelay:   s.TickGap,
		DrawDoneWait:   s.DrawDoneWait,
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
	fs.PlayerState = st         // §5.5：UnitStateSource 查灵兽/法宝实例的入口
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(int32(st.UID), UnitHero, 1, fightSelfOrder)
	// §5.5：出战灵兽/法宝按存档 id 追加登记（force=1，站位取英雄之后连续值）。
	// 未出战（id=0）或实例缺失时不登记，避免幽灵单位进 66 列表。
	if s := fs.summonInstance(st.FightSummonID); s != nil {
		fs.Ctx.RegisterAt(int32(s.SummonID), UnitSummon, 1, fightSummonOrder)
		// 体感修复（#68）：灵兽被动组登记（SkillLib ∪ Skills 双集合）——
		// 旧实现只登记玩家 UID，灵兽被动钩子（反震/化灵等）永不触发。
		raw := make([]string, 0, len(s.SkillLib)+len(s.Skills))
		raw = append(raw, s.SkillLib...)
		raw = append(raw, s.Skills...)
		registerSummonPassives(fs.Ctx, int32(s.SummonID), raw)
		// 触发框架（#59）：灵兽触发声明登记（同源双集合），round/enter/
		// hit/attacked/death/leave/cast 七事件的数据驱动出口
		registerSummonTriggers(fs.Ctx, int32(s.SummonID), raw)
		// stat_mod 注入通道（#61）：暴击类 13 条被动属性一次性结算进叠加层
		registerSummonStatMods(fs, int32(s.SummonID), s, raw)
	}
	if f := fs.fabaoInstance(st.FightFabaoID); f != nil {
		fs.Ctx.RegisterAt(fabaoFighterID(f.FabaoID), UnitFabao, 1, fightFabaoOrder)
	}
	for _, e := range fs.Enemies {
		fs.Ctx.RegisterAt(e.ID, UnitEnemy, 2, e.Order)
	}
	// 注入实时状态源：attackHandler 经 TurnCtx 读 iAttack 与目标血量（设计 §4.2）
	fs.Ctx.SetSource(fs)
	// M5：登记玩家被动技能组（触发钩子）与蓄势 rage 上限
	registerPassivesAtStart(fs.Ctx, int32(st.UID), st.Skills, st.Attrs)
	// 触发框架（#59/#设计块 G）：玩家技能表里的 trigger 声明登记——灵兽走
	// registerSummonTriggers，玩家此前只登记被动组、cast 事件无人消费
	// （风怒 141070「使用西风烈时获得风怒状态」的数据因此空转）。
	registerPlayerTriggers(fs.Ctx, int32(st.UID), st.Skills)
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
	// 62 同步多发灵兽（force=1，name/shape 取实例字段；灵兽 shape 用 resid）。
	if su := fs.summonInstance(st.FightSummonID); su != nil {
		name := su.Name
		if name == "" {
			name = strconv.FormatUint(uint64(su.TypeID), 10)
		}
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
			su.SummonID, name, fightSummonOrder, su.Resid), true))
	}
	// 64 添加法宝（fight_protocol.lua.dec「添加法宝」分支 / add_fabao.lua.dec:3-47）：
	// 法宝不是战士——62 会让客户端按战斗单位建出灵兽式模型（真机"法宝被当成
	// 宠物入场"实证）。参数 = fabao_id,owner_id,type_id,jingjie；客户端用 owner 的
	// force/order 自动定位法宝漂浮位（add_fabao.lua.dec:12-21），所以不传站位。
	// fabao_id 用 Ctx/325 同一编码空间（fabaoFighterID），保持全链路一致。
	if fa := fs.fabaoInstance(st.FightFabaoID); fa != nil {
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("64,%d,%d,%d,%d",
			fabaoFighterID(fa.FabaoID), st.UID, fa.TypeID, fa.Jingjie), true))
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
	// 15 初始气血帧：灵兽取实例 HP/MP/上限。法宝不是战斗单位（64 添加法宝，
	// 客户端 _fighter_list 里没有它），15 对未知 id 静默 no-op，不发。
	if su := fs.summonInstance(st.FightSummonID); su != nil {
		addProps(int32(su.SummonID), int32(su.HP), int32(su.MaxHP), int32(su.MP), int32(su.MaxMP))
	}
	init = append(init, fightbuilder.Cmd{2}, fightbuilder.Cmd{8})
	s.sendPacket(sess, BuildFightMsg(init, false))
	// 67/70/66 技能与操作面板（严格对齐 stub_login.py:2490-2537）：
	//   67 = [67, uid, skillId...] —— 第二个字段必须是 uid
	//   70 = [70, uid, "attack","skill",...] —— 必须是英文操作名，
	//        客户端拿它查本地文本；发技能 id 会显示 ???（真机踩过）
	//   66 = [66, uid...] —— 可操作列表（设计 §4.4：玩家 + 存活参战灵兽；
	//        法宝不在列表——客户端从不出 op=法宝 的 325，法宝施法由玩家点
	//        法宝按钮发 cmd="fabao"（fight_fabao_wnd.lua.dec:31），把法宝放
	//        进 66 会让回合引擎每回合等它 30 秒超时（真机日志实证）；
	//        准备完毕是独立命令 6，曾误拼成 "66,uid,6,uid"，6 会被客户端
	//        当成 fighter_id=6 的幽灵单位
	// 67/70 必须逐单位下发：Python 权威录像玩家与宠物各有独立两条，
	// 宠物不单独发 70 就没有任何按钮（stub_login.py:2495-2545）。
	// 按钮名一律英文小写，客户端拿它查本地文本；发中文/技能 id 会显示 ???。
	sendPanel67 := func(id int32, ids []uint32) {
		if len(ids) == 0 {
			return
		}
		parts := make([]string, 0, len(ids))
		for _, sid := range ids {
			parts = append(parts, strconv.FormatUint(uint64(sid), 10))
		}
		s.sendPacket(sess, buildFightMsgString("67,"+strconv.Itoa(int(id))+","+
			strings.Join(parts, ","), false))
	}
	sendPanel70 := func(id int32, buttons string) {
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("70,%d,%s", id, buttons), false))
	}
	// 玩家：完整按钮面板；67 技能列表走 castableSkillIDs 过滤管道
	//（剔被动/触发技 + 按当前装备系过滤 + 每组最高级——基线 castable_skill_list
	// 同口径）。325 施法校验仍用全量 st.Skills（fs.PlayerSkills 实时引用），
	// [67] 只过滤给客户端看的面板，存档不裁剪（基线同款两层口径）。
	sendPanel67(int32(st.UID), castableSkillIDs(st))
	sendPanel70(int32(st.UID), "attack,skill,defense,item,auto,escape,hold,summon,fabao,catch")
	// 出战灵兽：67 技能取实例 Skills（数字 id 原样发，短 id 如 9601 也保留），
	// 70 按钮更少（Python 同款）。法宝不发 67/70——它不是战斗单位，没有
	// 独立操作面板；玩家的 70 面板已含 "fabao" 按钮（施法入口见上 66 注释）。
	if su := fs.summonInstance(st.FightSummonID); su != nil {
		if ids, ok := fs.SkillList(int32(su.SummonID)); ok {
			sendPanel67(int32(su.SummonID), ids)
		}
		sendPanel70(int32(su.SummonID), "attack,skill,defense,hold")
	}
	ops := fs.turnOperators()
	s.sendPacket(sess, buildFightMsgString(BuildFightOperatorCmd(ops), false))
	// 6 准备完毕：66 里每个 op 都必须单独发一条 6（stub_login.py 同款）。
	// 旧实现只发玩家，客户端一直等灵兽/法宝就位 → 真机"点了技能没反应"。
	for _, op := range ops {
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("6,%d", op), false))
	}
	// 18 当前回合 + 19 回合开始 + 16 等待指令（整回合 19 只发一次）
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn), false))
	s.sendPacket(sess, buildFightMsgString("19", false))
	s.sendPacket(sess, buildFightMsgString("16,60", false))
	// 16,60 之后必须重发 6 就绪帧（Python 帧 75-76）：客户端收到才激活输入、
	// 玩家点技能才会发 325。旧实现只在 66 后发一次、16,60 后不重发 → 客户端
	// 一直"等待中"，全程零玩家施法帧（真机 08:22 录像实证）。
	s.sendReadyFrames(sess, ops)
	// 开启第 1 回合操作者队列并武装 30s 超时定时器（设计 §4.4）
	fs.beginTurn()
	s.armTurnFightTimer(sess)
	log.Printf("fight: uid=%d 开战 zhanmo=%v 敌人=%d", st.UID, zhanmo, len(fs.Enemies))
}

// sendReadyFrames 发 6 就绪帧：66 里每个 op 单独一条（stub_login.py 契约）。
// 两个调用点——开战 66 之后（Python 帧 70-71）、每回合 16,60 之后（Python 帧
// 75-76）。客户端在 16,60 后收到这批 6 才进入可输入状态；漏发则玩家点技能
// 不发 325，表现成"点了技能没反应、全程我方零出手"。
func (s *Server) sendReadyFrames(sess *session, ops []int32) {
	for _, op := range ops {
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("6,%d", op), false))
	}
}

// enemyTurn 旧实现已删除（T4.2）：单 builder casterID 固定 900001 把所有怪
// 的攻击合并成一次施法，是"敌方只有一人动作"的根因；新版在 fightturn.go，
// 每只活怪独立一条 7…8、走 composer 唯一出口。

// FinishFight 结束战斗（胜利/失败/逃跑三路径统一收场，设计 §3.4）：
// 只发"战斗立即结束"(UTF-8)，不发 61（互斥，Python 踩坑：_really_end 二次执行崩客户端）；
// 回满血蓝、回原场景；win=true 仅在敌方全灭时传入，斩妖计数只记胜利（设计 §3.2：逃跑不记）。
// HandleDrawDone 处理 324 rpc_server_draw_done：客户端演绎队列执行到桶尾
// normal_cmd_end 时发出（紧邻 prepare_next_turn 的回合 +1，fight.lua.dec:570-590）。
// 这是"客户端已画完本回合、回合数 +1 即将/已经执行"的唯一精确信号——下一回合
// 的 66/18/19/16/6 必须等它（或超时兜底）再发：18,N 由客户端协议层 parse 时
// **立即**硬设 set_cur_turn（fight_protocol.lua.dec:776，不入演绎队列），若在
// 队列 +1 之前到达，+1 后显示恒偏 +1（"第一回合直接跳到第三回合"根因；
// 固定 sleep 只是近似，长动画回合仍跳——20:36 版本实测）。
// 324 先到（客户端队列短于 TickGap）时记 DrawDoneTurn，settleTurn 挂起时见
// 即推进；后到时直接推进。读循环 goroutine 调用（与 325 同路）。
// HandleDrawDone 处理 324 rpc_server_draw_done：客户端演绎队列执行到桶尾
// normal_cmd_end 时先发 324 再 prepare_next_turn(+1)，是下一回合 18/19/16
// 的精确推进信号（见 settleTurn 的 324 门控）。实测客户端 payload 只有
// [i32 324]（len=4，不带回合号），因此不能用回合号判先后，改用三种状态：
//   - pending 挂起中：消费并推进（armedFor = 挂起回合号，beginNextTurn 内校验）；
//   - 结算前先到：记 DrawDoneEarly，settleTurn 看到后内联推进；
//   - 超时兜底后的迟到 324：IgnoreOneDrawDone 丢弃（否则下一回合结算会误判
//     "客户端已演完"而连发 18 跳回合）。
func (s *Server) HandleDrawDone(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil {
		return
	}
	fs := sess.battle
	if fs == nil || !fs.Active || fs.Finishing {
		return
	}
	fs.TurnMu.Lock()
	if fs.IgnoreOneDrawDone {
		fs.IgnoreOneDrawDone = false
		fs.TurnMu.Unlock()
		log.Printf("fight: uid=%d 丢弃迟到 324（超时兜底后）", sess.actor.State.UID)
		return
	}
	pending := fs.NextTurnPending
	armedFor := fs.PendingFor
	if pending {
		fs.NextTurnPending = false // take-once：324 先到者推进，超时回调作废
		fs.DrawDoneTurn = fs.Turn
	} else {
		fs.DrawDoneEarly = true // 先到：settleTurn 结算后立即消费
	}
	fs.TurnMu.Unlock()
	if pending {
		log.Printf("fight: uid=%d 收到 324，推进下一回合（挂起回合 %d）", sess.actor.State.UID, armedFor)
		s.beginNextTurn(sess, fs, armedFor)
	}
}

func (s *Server) FinishFight(sess *session, win bool) {
	fs := sess.battle
	if fs == nil || fs.Finishing {
		return
	}
	fs.Finishing = true
	fs.Active = false
	// 取消挂起的下一回合 324 门控定时器（收场后 beginNextTurn 不允许再推进——
	// 双保险：beginNextTurn 入口还查 Finishing）
	fs.TurnMu.Lock()
	if fs.NextTurnTimer != nil {
		fs.NextTurnTimer.Stop()
		fs.NextTurnTimer = nil
	}
	fs.TurnMu.Unlock()
	// 体感修复（#70）：参战灵兽收场恢复——与玩家同口径回满血蓝，写回实例。
	// 旧实现只回玩家：战死灵兽 HP=0/MaxHP>0 永残，再出战即 0 血。
	// 必须在 PlayerState 置 nil 前处理（summonByID 走 PlayerState 实时引用）。
	for _, sid := range fs.Ctx.SummonIDs() {
		if su := fs.summonByID(sid); su != nil {
			su.HP, su.MP = su.MaxHP, su.MaxMP
		}
	}
	// 生命周期收口（M2）：收场后战斗不再持有 PlayerState 实时引用，
	// 残留定时器/在途结算不会继续读写玩家实例状态（后续回血蓝走 st 本身）。
	fs.PlayerState = nil
	// 回满血蓝 + 回场景（服务端状态同步写；客户端可见的收场包延迟发——
	// 测试断言战后状态依赖同步语义）
	st := sess.actor.State
	st.HPMax = uint32(fs.PlayerMax)
	st.HP = uint32(fs.PlayerMax)
	st.MPMax = uint32(fs.PlayerMaxMP)
	st.MP = uint32(fs.PlayerMaxMP)
	st.SceneID, st.PosX, st.PosY = fs.BackScene, fs.BackX, fs.BackY
	s.saveCoord(st, "fight_return")
	// 收场演绎等待（2026-12-02 用户报告"最后一回合还没演绎动作直接退出战斗"）：
	// 对齐基线 _finish_fight 时序（stub_login.py:2128-2147）——发「战斗立即结束」
	// 前等死亡/倒地动画播完（默认 4s；_really_end 直接终止演绎队列，提前发
	// 就是"看着像瞬移回城"）。基线顺序：sleep 4.0 → 立即结束 → sleep 1.5 → 回城。
	delay := fs.FinishDelay
	if delay <= 0 {
		delay = fightFinishDelayDefault
	}
	go func() {
		time.Sleep(delay)
		s.sendPacket(sess, buildFightMsgString("战斗立即结束", true))
		time.Sleep(1500 * time.Millisecond)
		s.sendPacket(sess, BuildEnterScene(fs.BackScene, fs.BackX*16, fs.BackY*16))
		s.pushSceneNPCs(sess, fs.BackScene)
	}()
	// 斩妖计数：仅胜利（逃跑/失败不记，设计 §3.2）
	if win && fs.Zhado {
		st.ZhanmoKills++
		log.Printf("fight: uid=%d 斩妖击杀 %d/%d", st.UID, st.ZhanmoKills, st.ZhanmoNeed)
	}
	log.Printf("fight: uid=%d 战斗结束回城 scene=%d（收场演绎等待 %v）", st.UID, fs.BackScene, delay)
}
