package fs2server

// xuanguan_mechanics.go —— 无极玄关关卡机制（词缀）框架（设计 §7）。
//
// 数据驱动：embed/data/xuanguan_mechanics.json 定义机制、兼容规则与喊话文本；
// 每层按层号确定性抽取 1~2 个机制（5 层起，每 5 层与首领层 2 个）。运行时状态
// 挂在 TurnCtx.Mech 上，只对 FightModeXuanGuan 战斗初始化；普通遇敌/杀劫副本
// 不启用，行为完全不变。
//
// 本文件落地第一批 13 个低成本机制；第二批（同生共死/护主/转移/假死/血线锁/
// 护甲/模仿）与第三批（召唤/变身）先只做数据定义，运行时留待后续批次。

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"sort"
	"sync"
)

// XuanGuanMechanicDef 单个机制定义（数据文件 mechanics[] 元素）。
type XuanGuanMechanicDef struct {
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Tag           string             `json:"tag"`
	Batch         int                `json:"batch"`
	UnlockLevel   int32              `json:"unlock_level"`
	Weight        int                `json:"weight"`
	Prefix        string             `json:"prefix"`
	Bubble        string             `json:"bubble"`
	TriggerBubble string             `json:"trigger_bubble"`
	Params        map[string]float64 `json:"params"`
}

// XuanGuanMechanicsFile 机制数据文件。
type XuanGuanMechanicsFile struct {
	Version int `json:"version"`
	Rules   struct {
		StartLevel        int32   `json:"start_level"`
		SecondEvery       int32   `json:"second_every"`
		BossLevels        []int32 `json:"boss_levels"`
		AvoidRepeatLevels int32   `json:"avoid_repeat_levels"`
	} `json:"rules"`
	Mechanics      []XuanGuanMechanicDef `json:"mechanics"`
	ForbiddenPairs [][]string            `json:"forbidden_pairs"`
}

// xuanGuanMechanicTags 合法兼容性分组（设计 §7.3）。
var xuanGuanMechanicTags = map[string]bool{
	"kill_order": true, "defense": true, "tempo": true, "resource": true,
	"death": true, "control": true, "phase": true, "sustain": true,
}

// xuanGuanMechanicIDs 设计 §8 的 22 个机制 id（启动校验用）。
var xuanGuanMechanicIDs = map[string]bool{
	"revenge": true, "bomb": true, "totem": true, "counter": true, "enrage": true,
	"mana_burn": true, "cd_curse": true, "corpse_blast": true, "lifesteal": true,
	"heal_block": true, "death_link": true, "execute": true, "taunt_guard": true,
	"twin": true, "guardian": true, "transfer": true, "feign": true, "hp_lock": true,
	"armor": true, "mimic": true, "summon": true, "transform": true,
}

var (
	xuanGuanMechOnce  sync.Once
	xuanGuanMechData  *XuanGuanMechanicsFile
	xuanGuanMechError error
)

// LoadXuanGuanMechanics 加载并校验机制数据（同步一次，失败记日志返回 nil）。
func LoadXuanGuanMechanics() *XuanGuanMechanicsFile {
	xuanGuanMechOnce.Do(func() {
		raw, err := embedAll.ReadFile("embed/data/xuanguan_mechanics.json")
		if err != nil {
			xuanGuanMechError = err
			log.Printf("xuanguan_mechanics: 读机制数据失败: %v", err)
			return
		}
		var f XuanGuanMechanicsFile
		if err := json.Unmarshal(raw, &f); err != nil {
			xuanGuanMechError = err
			log.Printf("xuanguan_mechanics: 解析机制数据失败: %v", err)
			return
		}
		if err := validateXuanGuanMechanics(&f); err != nil {
			xuanGuanMechError = err
			log.Printf("xuanguan_mechanics: 机制数据校验失败: %v", err)
			return
		}
		xuanGuanMechData = &f
		log.Printf("xuanguan_mechanics: 载入 %d 个机制（第一批 %d 个）",
			len(f.Mechanics), countMechanicsBatch(&f, 1))
	})
	return xuanGuanMechData
}

func countMechanicsBatch(f *XuanGuanMechanicsFile, batch int) int {
	n := 0
	for _, d := range f.Mechanics {
		if d.Batch == batch {
			n++
		}
	}
	return n
}

// validateXuanGuanMechanics 启动校验（设计 §7.1）：未知 id、非法 tag、非法
// 禁止组合引用、空喊话文本。
func validateXuanGuanMechanics(f *XuanGuanMechanicsFile) error {
	if f == nil {
		return fmt.Errorf("空数据")
	}
	seen := map[string]bool{}
	for _, d := range f.Mechanics {
		if !xuanGuanMechanicIDs[d.ID] {
			return fmt.Errorf("未知机制 id=%q", d.ID)
		}
		if seen[d.ID] {
			return fmt.Errorf("重复机制 id=%q", d.ID)
		}
		seen[d.ID] = true
		if !xuanGuanMechanicTags[d.Tag] {
			return fmt.Errorf("机制 %s 非法 tag=%q", d.ID, d.Tag)
		}
		if d.Batch < 1 || d.Batch > 3 {
			return fmt.Errorf("机制 %s 非法批次 %d", d.ID, d.Batch)
		}
		if d.Bubble == "" {
			return fmt.Errorf("机制 %s 缺少开战喊话", d.ID)
		}
	}
	for _, p := range f.ForbiddenPairs {
		if len(p) != 2 || !seen[p[0]] || !seen[p[1]] {
			return fmt.Errorf("非法禁止组合 %v", p)
		}
	}
	return nil
}

// XuanGuanMechanicsError 数据加载错误（测试/启动诊断用）。
func XuanGuanMechanicsError() error { return xuanGuanMechError }

// xuanGuanMechIsBossLevel 判断是否首领层。
func xuanGuanMechIsBossLevel(f *XuanGuanMechanicsFile, level int32) bool {
	for _, b := range f.Rules.BossLevels {
		if b == level {
			return true
		}
	}
	return false
}

// xuanGuanMechForbidden 两个机制是否被禁止同层组合。
func xuanGuanMechForbidden(f *XuanGuanMechanicsFile, a, b string) bool {
	for _, p := range f.ForbiddenPairs {
		if (p[0] == a && p[1] == b) || (p[0] == b && p[1] == a) {
			return true
		}
	}
	return false
}

// xuanGuanPickCandidate 在首批机制中按层种子抽一个，排除 exclude 与同 tag。
func xuanGuanPickCandidate(f *XuanGuanMechanicsFile, level int32, exclude map[string]bool, tag string) *XuanGuanMechanicDef {
	if f == nil || level < f.Rules.StartLevel {
		return nil
	}
	cands := make([]XuanGuanMechanicDef, 0, len(f.Mechanics))
	for _, d := range f.Mechanics {
		// 第一/二/三批已全部实现（仍以 batch 字段保留批次信息）。
		if d.Batch > 3 || d.UnlockLevel > level {
			continue
		}
		if exclude[d.ID] {
			continue
		}
		if tag != "" && d.Tag == tag {
			continue
		}
		cands = append(cands, d)
	}
	if len(cands) == 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(int64(level)*7919 + int64(len(cands))))
	total := 0
	for _, d := range cands {
		w := d.Weight
		if w <= 0 {
			w = 1
		}
		total += w
	}
	r := rng.Intn(total)
	for i := range cands {
		w := cands[i].Weight
		if w <= 0 {
			w = 1
		}
		r -= w
		if r < 0 {
			return &cands[i]
		}
	}
	return &cands[len(cands)-1]
}

// SelectXuanGuanMechanics 每层确定性抽取 1~2 个机制（设计 §7.2）：
// 避开前 3 层主机制、同 tag 不重复、禁止组合不共存；找不到合法第二机制时
// 只保留 1 个，不强行叠加。
func SelectXuanGuanMechanics(level int32) []XuanGuanMechanicDef {
	f := LoadXuanGuanMechanics()
	if f == nil || level < f.Rules.StartLevel {
		return nil
	}
	// 逐层递推主机制（带记忆化），保证「与前 3 层实际主机制不重复」，
	// 而不是只避开未避重的原始抽签结果。
	memo := map[int32]string{}
	var primaryOf func(int32) string
	primaryOf = func(l int32) string {
		if l < f.Rules.StartLevel {
			return ""
		}
		if id, ok := memo[l]; ok {
			return id
		}
		avoid := map[string]bool{}
		for d := int32(1); d <= f.Rules.AvoidRepeatLevels; d++ {
			if p := primaryOf(l - d); p != "" {
				avoid[p] = true
			}
		}
		id := ""
		if p := xuanGuanPickCandidate(f, l, avoid, ""); p != nil {
			id = p.ID
		}
		memo[l] = id
		return id
	}
	firstID := primaryOf(level)
	if firstID == "" {
		return nil
	}
	var first *XuanGuanMechanicDef
	for i := range f.Mechanics {
		if f.Mechanics[i].ID == firstID {
			first = &f.Mechanics[i]
			break
		}
	}
	if first == nil {
		return nil
	}
	out := []XuanGuanMechanicDef{*first}
	wantTwo := level%f.Rules.SecondEvery == 0 || xuanGuanMechIsBossLevel(f, level)
	if !wantTwo {
		return out
	}
	exclude := map[string]bool{first.ID: true}
	for d := int32(1); d <= f.Rules.AvoidRepeatLevels; d++ {
		if p := primaryOf(level - d); p != "" {
			exclude[p] = true
		}
	}
	second := xuanGuanPickCandidate(f, level, exclude, first.Tag)
	if second == nil || xuanGuanMechForbidden(f, first.ID, second.ID) {
		return out
	}
	return append(out, *second)
}

// ---------- 运行时状态 ----------

// xuanGuanMechRuntime 一场玄关战斗的机制运行时（挂在 TurnCtx.Mech）。
type xuanGuanMechRuntime struct {
	level int32
	defs  []XuanGuanMechanicDef
	ids   map[string]bool

	totemID     int32 // 阵眼
	healBlockID int32 // 禁疗图腾
	bombID      int32 // 自爆怪
	bombFuse    int32
	guardID     int32 // 护卫

	enraged       bool
	revengeStacks int32
	counterOn     bool
	deathLinkDR   map[int32]int32 // 敌人 fighter_id → 剩余减伤回合
	executeMarks  map[int32]int32 // 玩家 fighter_id → 剩余处决回合
	tauntRounds   map[int32]int32 // 玩家 fighter_id → 剩余嘲讽回合

	// —— 第二批机制运行时（设计 §8.2）——
	twinIDs     []int32       // 同生共死链接的两只怪
	twinRevives map[int32]int // 每只已复活次数
	// twinPending 待复活队列（fighter_id → 满血值），回合末统一用 40 重建实体。
	// 不能立刻复活：客户端执行 82 已经 del_fighter 删掉实体，此时发 4 加血
	// 打在一个不存在的对象上会被静默丢弃，实体永远回不来（真机实证）。
	twinPending map[int32]int32

	guardianBossID  int32 // 护主复活的 Boss
	guardianGuardID int32 // 命匣
	guardianRevives int   // 已复活次数
	guardianPending int32 // >0 = 应复活的回合号（0 = 无待复活）

	transferBossID  int32 // 伤害转移：承受方
	transferGuardID int32 // 伤害转移：替身

	feignID      int32 // 假死单位
	feignPending int32 // >0 = 假死到期回合号
	feignUsed    bool  // 假死已消费（只触发一次）

	hpLockBossID int32   // 血线锁 Boss
	hpLockGuards []int32 // 解锁血线所需的非 Boss 护卫

	armorID        int32 // 护甲单位
	armorLayers    int32 // 剩余护甲层数
	armorJustBroke bool  // 本回合有甲片破碎（回合末喊话用）

	mimicID     int32  // 模仿者
	mimicReady  string // 本回合可复制的玩家技能
	mimicQueued string // 本回合玩家刚用过的有害技能（下回合生效）
	mimicCD     int    // 复制冷却剩余回合

	// —— 第三批机制运行时（设计 §8.3）——
	summonID    int32   // 召唤者
	summonedIDs []int32 // 当前存活/待献祭的召唤物
	summonBuffs int     // 已获得献祭加攻次数（封顶 max）

	transformBossID int32 // 阶段变身 Boss
	transformDone   bool  // 已进入二阶段

	reacting bool // 机制自身施法重入保护
}

func (m *xuanGuanMechRuntime) has(id string) bool {
	return m != nil && m.ids[id]
}

func (m *xuanGuanMechRuntime) param(id, key string, def float64) int64 {
	if m == nil {
		return int64(def)
	}
	for _, d := range m.defs {
		if d.ID == id {
			if v, ok := d.Params[key]; ok {
				return int64(v)
			}
		}
	}
	return int64(def)
}

// newXuanGuanMechRuntime 初始化运行时并给机制源改名（设计 §6.2/§7）。
func newXuanGuanMechRuntime(level int32, enemies []*FightEnemy) *xuanGuanMechRuntime {
	defs := SelectXuanGuanMechanics(level)
	if len(defs) == 0 {
		return nil
	}
	m := &xuanGuanMechRuntime{
		level: level, defs: defs, ids: map[string]bool{},
		deathLinkDR:  map[int32]int32{},
		executeMarks: map[int32]int32{},
		tauntRounds:  map[int32]int32{},
		twinRevives:  map[int32]int{},
		twinPending:  map[int32]int32{},
	}
	for _, d := range defs {
		m.ids[d.ID] = true
		m.bombFuse = int32(m.param("bomb", "fuse", 3))
	}
	// 机制源挑怪：阵眼/禁疗/自爆优先后排非首领，护卫优先前排。
	used := map[int32]bool{}
	alive := make([]*FightEnemy, 0, len(enemies))
	for _, e := range enemies {
		if e != nil && e.HP > 0 {
			alive = append(alive, e)
		}
	}
	pickBy := func(front bool) *FightEnemy {
		var best *FightEnemy
		for _, e := range alive {
			if used[e.ID] {
				continue
			}
			if best == nil {
				best = e
				continue
			}
			if front {
				if e.Order < best.Order {
					best = e
				}
			} else {
				if e.Order > best.Order {
					best = e
				}
			}
		}
		if best != nil {
			used[best.ID] = true
		}
		return best
	}
	mark := func(def XuanGuanMechanicDef) int32 {
		e := pickBy(def.ID == "taunt_guard")
		if e == nil {
			return 0
		}
		if def.Prefix != "" {
			e.Name = def.Prefix + "·" + e.Name
		}
		return e.ID
	}
	for _, d := range defs {
		switch d.ID {
		case "totem":
			m.totemID = mark(d)
		case "heal_block":
			m.healBlockID = mark(d)
		case "bomb":
			m.bombID = mark(d)
		case "taunt_guard":
			m.guardID = mark(d)
		}
	}
	// —— 第二批机制源（设计 §8.2）——
	// pickUnused 在未被占用的存活敌人中取一只：strongest 按血量、front 按站位。
	pickUnused := func(strongest, front bool) *FightEnemy {
		var best *FightEnemy
		for _, e := range alive {
			if used[e.ID] {
				continue
			}
			if best == nil {
				best = e
				continue
			}
			better := false
			switch {
			case strongest:
				better = e.MaxHP > best.MaxHP
			case front:
				better = e.Order < best.Order
			default:
				better = e.Order > best.Order
			}
			if better {
				best = e
			}
		}
		if best != nil {
			used[best.ID] = true
		}
		return best
	}
	strongest := func() *FightEnemy {
		var best *FightEnemy
		for _, e := range alive {
			if best == nil || e.MaxHP > best.MaxHP {
				best = e
			}
		}
		return best
	}
	prefixName := func(e *FightEnemy, id string) {
		if e == nil {
			return
		}
		for _, d := range m.defs {
			if d.ID == id && d.Prefix != "" {
				e.Name = d.Prefix + "·" + e.Name
				return
			}
		}
	}
	// 护主/转移/血线锁/假死都以“最强敌人”为 Boss 基准（真实首领层天然最大）。
	var boss *FightEnemy
	if m.has("guardian") || m.has("transfer") || m.has("hp_lock") {
		boss = strongest()
		if boss != nil {
			used[boss.ID] = true // Boss 预留，命匣/替身不再选它
		}
	}
	if m.has("guardian") && boss != nil {
		m.guardianBossID = boss.ID
		if g := pickUnused(false, false); g != nil && g.ID != boss.ID {
			m.guardianGuardID = g.ID
			prefixName(g, "guardian")
		}
	}
	if m.has("hp_lock") && boss != nil {
		m.hpLockBossID = boss.ID
		prefixName(boss, "hp_lock")
		for _, e := range alive {
			if e.ID != boss.ID {
				m.hpLockGuards = append(m.hpLockGuards, e.ID)
			}
		}
	}
	if m.has("transfer") {
		if m.guardianBossID != 0 {
			m.transferBossID = m.guardianBossID
		} else if boss != nil {
			m.transferBossID = boss.ID
		}
		if g := pickUnused(true, false); g != nil && g.ID != m.transferBossID {
			m.transferGuardID = g.ID
			prefixName(g, "transfer")
		}
	}
	if m.has("twin") {
		// 优先两只未占用、站位相邻的怪（按 Order 升序取前两只）。
		picks := make([]*FightEnemy, 0, len(alive))
		for _, e := range alive {
			if !used[e.ID] {
				picks = append(picks, e)
			}
		}
		sort.Slice(picks, func(i, j int) bool { return picks[i].Order < picks[j].Order })
		if len(picks) < 2 {
			picks = append(picks[:0], alive...)
			sort.Slice(picks, func(i, j int) bool { return picks[i].Order < picks[j].Order })
		}
		if len(picks) >= 2 {
			m.twinIDs = []int32{picks[0].ID, picks[1].ID}
			used[picks[0].ID] = true
			used[picks[1].ID] = true
			prefixName(picks[0], "twin")
			prefixName(picks[1], "twin")
		}
	}
	if m.has("feign") {
		if e := pickUnused(true, false); e != nil {
			m.feignID = e.ID
			prefixName(e, "feign")
		}
	}
	if m.has("armor") {
		if e := pickUnused(true, true); e != nil {
			m.armorID = e.ID
			m.armorLayers = int32(m.param("armor", "layers", 8))
			prefixName(e, "armor")
		}
	}
	if m.has("mimic") {
		if e := pickUnused(false, false); e != nil {
			m.mimicID = e.ID
			prefixName(e, "mimic")
		}
	}
	// —— 第三批机制源（设计 §8.3）——
	if m.has("summon") {
		if e := pickUnused(false, false); e != nil {
			m.summonID = e.ID
			prefixName(e, "summon")
		}
	}
	if m.has("transform") {
		tb := boss
		if tb == nil {
			tb = strongest()
		}
		if tb != nil {
			m.transformBossID = tb.ID // 名字在真正变身时才加前缀
		}
	}
	return m
}

// xuanGuanBattleStart 开战初始化（设计 §7.4 OnBattleStart）：抽取机制、记录
// 来源单位、发送开战喊话。只对无极玄关战斗调用。
func (s *Server) xuanGuanBattleStart(fs *BattleState) {
	if fs == nil {
		return
	}
	if fs.Mode != FightModeXuanGuan || fs.Ctx == nil {
		return
	}
	m := newXuanGuanMechRuntime(fs.XuanGuanLevel, fs.Enemies)
	if m == nil {
		return
	}
	fs.Ctx.Mech = m
	msgs := make([]string, 0, len(m.defs))
	src := int32(0)
	for _, d := range m.defs {
		msgs = append(msgs, d.Bubble)
		if src == 0 {
			src = m.sourceOf(d.ID)
		}
	}
	if src == 0 && len(fs.Enemies) > 0 {
		src = fs.Enemies[0].ID
	}
	if src != 0 && len(msgs) > 0 {
		s.SendBattleSays(fs, src, msgs, 3)
	}
	// 护卫嘲讽从第 1 回合起生效（每 3 回合续 2 回合）。
	if m.has("taunt_guard") {
		s.mechApplyGuardTaunt(fs, m)
	}
}

// sourceOf 机制来源单位（喊话用）。
func (m *xuanGuanMechRuntime) sourceOf(id string) int32 {
	switch id {
	case "totem":
		return m.totemID
	case "heal_block":
		return m.healBlockID
	case "bomb":
		return m.bombID
	case "taunt_guard":
		return m.guardID
	case "twin":
		if len(m.twinIDs) > 0 {
			return m.twinIDs[0]
		}
	case "guardian":
		if m.guardianGuardID != 0 {
			return m.guardianGuardID
		}
		return m.guardianBossID
	case "transfer":
		return m.transferGuardID
	case "feign":
		return m.feignID
	case "hp_lock":
		return m.hpLockBossID
	case "armor":
		return m.armorID
	case "mimic":
		return m.mimicID
	case "summon":
		return m.summonID
	case "transform":
		return m.transformBossID
	}
	return 0
}

// ---------- 伤害/治疗钩子（引擎侧） ----------

// mechIncomingDamage 受伤前机制修正（设计 §9 OnBeforeDamage）：假死补刀、伤害
// 转移、阵眼减伤、同命锁链减伤、护甲层数、血线锁。仅对敌方目标生效。
func (e *engine) mechIncomingDamage(target int32, dmg int64) int64 {
	m := e.ctx.Mech
	if m == nil || dmg <= 0 || !e.ctx.IsEnemyUnit(target) {
		return dmg
	}
	// 假死补刀（设计 §8.2 feign）：假死期间的任何直接伤害都致命。
	if m.has("feign") && m.feignID != 0 && target == m.feignID && m.feignPending > 0 {
		hp, _, ok := e.ctx.HPInfoOf(target)
		if ok && hp > 0 {
			m.feignPending = 0
			remain := int64(hp) + int64(e.groupHPDelta(target))
			if remain < 1 {
				remain = 1
			}
			return remain
		}
	}
	// 伤害转移（设计 §8.2 transfer）：Boss 受伤的 60% 转给存活护卫。
	if m.has("transfer") && m.transferBossID != 0 && target == m.transferBossID &&
		m.transferGuardID != 0 && e.enemyAlive(m.transferGuardID) {
		moved := dmg * m.param("transfer", "pct", 60) / 100
		if moved > 0 {
			if pct, ok := e.hpPercentAfter(m.transferGuardID, -int32(moved)); ok {
				e.g.Rows = append(e.g.Rows, EffectRow{Target: m.transferGuardID, Value: -int32(moved), Kind: "hp", Hit: true})
				e.g.Percents = append(e.g.Percents, PercentRow{Target: m.transferGuardID, Prop: "iHpPercent", Value: pct})
				e.env.DealtTotal += moved
			}
			dmg -= moved
		}
	}
	if m.has("totem") && m.totemID != 0 && target != m.totemID && e.enemyAlive(m.totemID) {
		red := m.param("totem", "reduce_pct", 30)
		dmg = dmg * (100 - red) / 100
	}
	if n := m.deathLinkDR[target]; n > 0 {
		red := m.param("death_link", "dr_pct", 15)
		dmg = dmg * (100 - red) / 100
	}
	// 护甲层数（设计 §8.2 armor）：每层 10% 减伤，上限 80%，破层在受伤后。
	if m.has("armor") && m.armorID != 0 && target == m.armorID && m.armorLayers > 0 {
		per := m.param("armor", "per_pct", 10)
		maxP := m.param("armor", "max_pct", 80)
		red := int64(m.armorLayers) * per
		if red > maxP {
			red = maxP
		}
		dmg = dmg * (100 - red) / 100
	}
	// 阶段变身护盾（设计 §8.3 transform）：二阶段 Boss 受到的伤害减免。
	if m.has("transform") && m.transformDone && m.transformBossID != 0 && target == m.transformBossID {
		shield := m.param("transform", "shield_pct", 30)
		dmg = dmg * (100 - shield) / 100
	}
	// 血线锁（设计 §8.2 hp_lock）：护卫未清时 Boss 血量不能跌破档位。
	if m.has("hp_lock") && m.hpLockBossID != 0 && target == m.hpLockBossID {
		if floor := e.hpLockFloor(m); floor > 0 {
			if hp, _, ok := e.ctx.HPInfoOf(target); ok {
				remain := int64(hp) + int64(e.groupHPDelta(target)) - dmg
				if remain < floor {
					dmg = int64(hp) + int64(e.groupHPDelta(target)) - floor
					if dmg < 0 {
						dmg = 0
					}
				}
			}
		}
	}
	if dmg > 0 && dmg < 1 {
		dmg = 1
	}
	return dmg
}

// hpLockFloor 血线锁当前允许触及的最低血量（0 = 已解锁/不锁）。
// 0 护卫阵亡 → 锁 50%；1 个 → 锁 20%；≥2 个 → 完全解锁。
func (e *engine) hpLockFloor(m *xuanGuanMechRuntime) int64 {
	if m == nil || m.hpLockBossID == 0 {
		return 0
	}
	_, maxHP, ok := e.ctx.HPInfoOf(m.hpLockBossID)
	if !ok || maxHP <= 0 {
		return 0
	}
	dead := 0
	for _, id := range m.hpLockGuards {
		if !e.enemyAlive(id) {
			dead++
		}
	}
	if dead >= 2 {
		return 0
	}
	pct := m.param("hp_lock", "lock1_pct", 50)
	if dead == 1 {
		pct = m.param("hp_lock", "lock2_pct", 20)
	}
	return int64(maxHP) * pct / 100
}

func (e *engine) enemyAlive(fid int32) bool {
	hp, _, ok := e.ctx.HPInfoOf(fid)
	return ok && hp > 0
}

// mechAfterDamage 受伤后机制（设计 §9 OnAfterDamage）：吸血、反击姿态。
func (e *engine) mechAfterDamage(target int32, dmg int64, physical bool) {
	m := e.ctx.Mech
	if m == nil || dmg <= 0 || m.reacting {
		return
	}
	// 吸血：敌方造成直接伤害时按比例回血。
	if m.has("lifesteal") && e.ctx.IsEnemyUnit(e.env.Caster) && !e.ctx.IsEnemyUnit(target) {
		heal := dmg * m.param("lifesteal", "pct", 20) / 100
		if heal > 0 {
			e.emitHeal(e.env.Caster, heal, false)
		}
	}
	// 反击姿态：处于姿态的敌人被玩家/灵兽直接伤害时反弹。
	if m.has("counter") && m.counterOn && e.ctx.IsEnemyUnit(target) &&
		!e.ctx.IsEnemyUnit(e.env.Caster) && e.enemyAlive(target) {
		reflect := dmg * m.param("counter", "reflect_pct", 25) / 100
		if _, maxHP, ok := e.ctx.HPInfoOf(e.env.Caster); ok && maxHP > 0 {
			cap := int64(maxHP) * m.param("counter", "cap_pct", 25) / 100
			if cap > 0 && reflect > cap {
				reflect = cap
			}
		}
		if reflect > 0 {
			if pct, ok := e.hpPercentAfter(e.env.Caster, -int32(reflect)); ok {
				e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: -int32(reflect), Kind: "hp", Hit: true})
				e.g.Percents = append(e.g.Percents, PercentRow{Target: e.env.Caster, Prop: "iHpPercent", Value: pct})
				e.env.DealtTotal += reflect
			}
		}
	}
	// 护甲层数：每次直接伤害破 1 层（设计 §8.2 armor）。
	if m.has("armor") && m.armorID != 0 && target == m.armorID && m.armorLayers > 0 {
		m.armorLayers--
		m.armorJustBroke = true
	}
}

// mechHealAmount 治疗量机制修正（设计 §9 OnHeal）：禁疗图腾让玩家/灵兽受到
// 的治疗减半，图腾死亡即解除。
func (e *engine) mechHealAmount(target int32, heal int64) int64 {
	m := e.ctx.Mech
	if m == nil || heal <= 0 {
		return heal
	}
	if m.has("heal_block") && m.healBlockID != 0 && !e.ctx.IsEnemyUnit(target) && e.enemyAlive(m.healBlockID) {
		red := m.param("heal_block", "reduce_pct", 50)
		heal = heal * (100 - red) / 100
	}
	return heal
}

// ---------- 行动结算 / 回合末钩子（Server 侧） ----------

// xuanGuanAfterPlan 每次 CastPlan 死亡结算后（设计 §9 OnActionResolved）：
// 复仇亡语、尸爆链、同命锁链。机制自身施法通过 reacting 防递归。
func (s *Server) xuanGuanAfterPlan(sess *session, tables *FightTables, plan *CastPlan) {
	if sess == nil || plan == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || m.reacting {
		return
	}
	died := planDiedIDs(plan)
	enemyDeaths := make([]int32, 0, len(died))
	for _, id := range died {
		if e := fs.enemyByID(id); e != nil && e.HP <= 0 {
			enemyDeaths = append(enemyDeaths, id)
		}
	}
	if len(enemyDeaths) == 0 {
		return
	}
	// 复仇亡语：剩余敌人加攻/加速，最多 2 层。
	if m.has("revenge") && m.revengeStacks < int32(m.param("revenge", "max_stacks", 2)) {
		m.revengeStacks++
		atkPct := m.param("revenge", "atk_pct", 30)
		spdPct := m.param("revenge", "speed_pct", 20)
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			attrs := map[string]int32{
				"iAttack": int32(int64(e.Attack) * atkPct / 100),
				"iSpeed":  int32(int64(e.Order) * spdPct / 100),
			}
			fs.Ctx.AddState(e.ID, &activeState{
				Key:   fmt.Sprintf("玄关复仇%d", m.revengeStacks),
				Attrs: attrs,
			})
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关复仇"})
		}
		m.bubbleFor(s, fs, "revenge")
	}
	// 同命锁链：其余敌人回复 25% 气血并获得 2 回合 15% 减伤。
	if m.has("death_link") {
		healPct := m.param("death_link", "heal_pct", 25)
		turns := int32(m.param("death_link", "turns", 2))
		rows := make([]EffectRow, 0, len(fs.Enemies))
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			gain := int32(int64(e.MaxHP) * healPct / 100)
			if gain > 0 {
				rows = append(rows, EffectRow{Target: e.ID, Value: gain, Kind: "hp"})
			}
			m.deathLinkDR[e.ID] = turns
		}
		if len(rows) > 0 {
			s.mechCastRows(fs, sess, tables, m, enemyDeaths[0], rows, nil, nil)
		}
		m.bubbleFor(s, fs, "death_link")
	}
	// 尸爆链：每具尸体按玩家最大气血比例爆炸，同行动每多一具 +10%。
	if m.has("corpse_blast") {
		basePct := m.param("corpse_blast", "hp_pct", 12)
		extraPct := m.param("corpse_blast", "extra_pct", 10)
		rows := make([]EffectRow, 0, len(fs.Players))
		pct := basePct + extraPct*int64(len(enemyDeaths)-1)
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 {
				continue
			}
			maxHP, ok := fs.unitMaxHP(p.HeroFID)
			if !ok || maxHP <= 0 {
				continue
			}
			dmg := int32(int64(maxHP) * pct / 100)
			if dmg > 0 {
				rows = append(rows, EffectRow{Target: p.HeroFID, Value: -dmg, Kind: "hp", Hit: true})
			}
		}
		if len(rows) > 0 {
			s.mechCastRows(fs, sess, tables, m, enemyDeaths[0], rows, nil, nil)
		}
		m.bubbleFor(s, fs, "corpse_blast")
	}
	// —— 第二批：同生共死 / 护主复活 / 假死 ——
	// 同生共死（设计 §8.2 twin）：同一次行动只死 1 只 → 行动结束满血复活；
	// 同一次行动两只全死才永久死亡（最多复活 max_revives 次）。
	if m.has("twin") && len(m.twinIDs) >= 2 {
		deadN := 0
		for _, id := range m.twinIDs {
			if enemyDiedIn(id, enemyDeaths) {
				deadN++
			}
		}
		if deadN == 1 {
			for _, id := range m.twinIDs {
				if !enemyDiedIn(id, enemyDeaths) {
					continue
				}
				if m.twinRevives == nil {
					m.twinRevives = map[int32]int{}
				}
				if m.twinRevives[id] >= int(m.param("twin", "max_revives", 2)) {
					break
				}
				e := fs.enemyByID(id)
				if e == nil {
					break
				}
				gain := int32(int64(e.MaxHP) * m.param("twin", "revive_percent", 100) / 100)
				if gain < 1 {
					gain = 1
				}
				m.twinRevives[id]++
				// 只登记，不立刻下发：客户端执行 82 时已 del_fighter 删掉实体，
				// 此刻发 4 加血会打在不存在的对象上被静默丢弃（真机实证：
				// 服务端血量恢复但客户端实体消失）。改由回合末 flushTwinRevives
				// 用 40 重建实体 + 15 刷血条。
				if m.twinPending == nil {
					m.twinPending = map[int32]int32{}
				}
				m.twinPending[id] = gain
				log.Printf("xuanguan_mech: twin 登记待复活 id=%d hp=%d revives=%d",
					id, gain, m.twinRevives[id])
				m.bubbleFor(s, fs, "twin")
				break
			}
		}
	}
	// 护主复活（设计 §8.2 guardian）：命匣存活时 Boss 死亡 → 下回合末满血复活。
	if m.has("guardian") && m.guardianBossID != 0 {
		guardAlive := m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID)
		if enemyDiedIn(m.guardianBossID, enemyDeaths) {
			if guardAlive && m.guardianRevives < int(m.param("guardian", "max_revives", 2)) &&
				m.guardianPending == 0 {
				m.guardianPending = fs.Turn.Load() + 1
				m.bubbleFor(s, fs, "guardian")
			}
		}
		if m.guardianPending > 0 && !guardAlive {
			m.guardianPending = 0 // 命匣已破：取消待复活
		}
	}
	// 假死（设计 §8.2 feign）：首次死亡进入假死 1 回合，期间再受伤永久死亡；
	// 未被补刀则回合末按 revive_pct 复活（只触发一次）。
	if m.has("feign") && m.feignID != 0 && !m.feignUsed && enemyDiedIn(m.feignID, enemyDeaths) {
		m.feignUsed = true
		m.feignPending = fs.Turn.Load() + int32(m.param("feign", "turns", 1))
		// 以 1 点气血维持“假死可补刀”状态；回合末未死再复活。
		s.mechCastRows(fs, sess, tables, m, m.manaBurnCaster(fs),
			[]EffectRow{{Target: m.feignID, Value: 1, Kind: "hp"}}, nil, nil)
		m.bubbleFor(s, fs, "feign")
	}
}

// enemyDiedIn 本次行动死亡列表是否包含某单位。
func enemyDiedIn(id int32, died []int32) bool {
	for _, d := range died {
		if d == id {
			return true
		}
	}
	return false
}

// enemyAliveID 敌方单位是否存活（含站位登记校验）。
func enemyAliveID(fs *BattleState, id int32) bool {
	if fs == nil || fs.Ctx == nil {
		return false
	}
	hp, _, ok := fs.Ctx.HPInfoOf(id)
	return ok && hp > 0
}

// twinPartner 同生共死中另一只存活链接怪（全死时回落任意活怪，仅作施法者）。
func (m *xuanGuanMechRuntime) twinPartner(fs *BattleState, dead int32) int32 {
	for _, id := range m.twinIDs {
		if id != dead && enemyAliveID(fs, id) {
			return id
		}
	}
	return m.manaBurnCaster(fs)
}

// xuanGuanRoundEnd 回合末机制（设计 §9 OnRoundEnd）：狂暴、自爆、法力燃烧、
// CD 诅咒、处决、护卫嘲讽、反击姿态与减伤倒计时。
func (s *Server) xuanGuanRoundEnd(sess *session, tables *FightTables) {
	if sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || fs.Finishing {
		return
	}
	turn := fs.Turn.Load()
	// 反击姿态：偶数回合激活（每 2 回合 1 回合）。
	if m.has("counter") {
		m.counterOn = (turn+1)%2 == 0
	}
	// 同命锁链减伤倒计时。
	for id, n := range m.deathLinkDR {
		if n <= 1 {
			delete(m.deathLinkDR, id)
		} else {
			m.deathLinkDR[id] = n - 1
		}
	}
	// 狂暴计时：第 N 回合起永久增攻/增速（只触发一次）。
	if m.has("enrage") && !m.enraged && turn >= int32(m.param("enrage", "turn", 8)) {
		m.enraged = true
		atkPct := m.param("enrage", "atk_pct", 80)
		spdPct := m.param("enrage", "speed_pct", 30)
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关狂暴", Attrs: map[string]int32{
				"iAttack": int32(int64(e.Attack) * atkPct / 100),
				"iSpeed":  int32(int64(e.Order) * spdPct / 100),
			}})
		}
		m.bubbleFor(s, fs, "enrage")
	}
	// 倒计时自爆：被控时引信暂停；归零对全队造成大额伤害并自毁。
	if m.has("bomb") && m.bombID != 0 {
		if b := fs.enemyByID(m.bombID); b != nil && b.HP > 0 {
			if !fs.Ctx.HasFlag(b.ID, FlagNoAct) {
				m.bombFuse--
			}
			if m.bombFuse <= 0 {
				rows := make([]EffectRow, 0, len(fs.Players))
				hpPct := m.param("bomb", "hp_pct", 30)
				for _, uid := range fs.sortedPlayerUIDs() {
					p := fs.Players[uid]
					if p == nil || p.HP <= 0 {
						continue
					}
					maxHP, _ := fs.unitMaxHP(p.HeroFID)
					dmg := int32(int64(maxHP) * hpPct / 100)
					if dmg > 0 {
						rows = append(rows, EffectRow{Target: p.HeroFID, Value: -dmg, Kind: "hp", Hit: true})
					}
				}
				m.bubbleFor(s, fs, "bomb")
				// 组流 W2：die 目标必须在同组带负伤害行——补一条自毁伤害。
				selfDmg := int32(-b.MaxHP)
				if selfDmg >= 0 {
					selfDmg = -999999
				}
				rows = append(rows, EffectRow{Target: b.ID, Value: selfDmg, Kind: "hp", Hit: true})
				s.mechCastRows(fs, sess, tables, m, b.ID, rows, nil, []int32{b.ID})
				m.bombID = 0
			}
		}
	}
	// 法力燃烧：每回合烧 15% 最大法力；见底时敌方回血 10% 最大气血。
	if m.has("mana_burn") {
		mpPct := m.param("mana_burn", "mp_pct", 15)
		healPct := m.param("mana_burn", "heal_pct", 10)
		rows := make([]EffectRow, 0, 4)
		drained := false
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 {
				continue
			}
			mp, maxMP, ok := fs.Ctx.MPInfoOf(p.HeroFID)
			if !ok || maxMP <= 0 || mp <= 0 {
				continue
			}
			loss := int32(int64(maxMP) * mpPct / 100)
			if loss > mp {
				loss = mp
			}
			if loss > 0 {
				rows = append(rows, EffectRow{Target: p.HeroFID, Value: -loss, Kind: "mp"})
			}
			if mp-loss <= 0 {
				drained = true
			}
		}
		if drained {
			for _, e := range fs.Enemies {
				if e == nil || e.HP <= 0 || e.MaxHP <= 0 {
					continue
				}
				gain := int32(int64(e.MaxHP) * healPct / 100)
				if gain > 0 {
					rows = append(rows, EffectRow{Target: e.ID, Value: gain, Kind: "hp"})
				}
			}
		}
		if len(rows) > 0 {
			s.mechCastRows(fs, sess, tables, m, m.manaBurnCaster(fs), rows, nil, nil)
		}
	}
	// 技能冷却诅咒：每 3 回合随机延长 2 个玩家技能 CD +1。
	if m.has("cd_curse") && turn%int32(m.param("cd_curse", "every", 3)) == 0 {
		add := int32(m.param("cd_curse", "add", 1))
		nSkills := int(m.param("cd_curse", "skills", 2))
		rng := rand.New(rand.NewSource(int64(turn)*31 + 17))
		changed := false
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 || p.St == nil || len(p.St.Skills) == 0 {
				continue
			}
			skills := append([]uint32(nil), p.St.Skills...)
			rng.Shuffle(len(skills), func(i, j int) { skills[i], skills[j] = skills[j], skills[i] })
			for i := 0; i < nSkills && i < len(skills); i++ {
				sid := fmt.Sprintf("%d", skills[i])
				left, _ := fs.Ctx.CDLeft(p.HeroFID, sid)
				fs.Ctx.SetCD(p.HeroFID, sid, left+add)
				changed = true
			}
		}
		if changed {
			m.bubbleFor(s, fs, "cd_curse")
		}
	}
	// 处决标记：每 3 回合标记 2 名玩家 2 回合，到期时低血受巨额伤害。
	if m.has("execute") {
		threshold := int64(m.param("execute", "hp_threshold", 40))
		dmgPct := m.param("execute", "damage_pct", 50)
		turns := int32(m.param("execute", "turns", 2))
		rows := make([]EffectRow, 0, 2)
		for fid, n := range m.executeMarks {
			if n <= 1 {
				delete(m.executeMarks, fid)
				hp, maxHP, ok := fs.Ctx.HPInfoOf(fid)
				if !ok || maxHP <= 0 || hp <= 0 {
					continue
				}
				if int64(hp)*100 < int64(maxHP)*threshold {
					dmg := int32(int64(maxHP) * dmgPct / 100)
					if dmg > 0 {
						rows = append(rows, EffectRow{Target: fid, Value: -dmg, Kind: "hp", Hit: true})
					}
				}
			} else {
				m.executeMarks[fid] = n - 1
			}
		}
		if turn%int32(m.param("execute", "every", 3)) == 0 {
			limit := int(m.param("execute", "targets", 2))
			for _, uid := range fs.sortedPlayerUIDs() {
				if limit <= 0 {
					break
				}
				p := fs.Players[uid]
				if p == nil || p.HP <= 0 {
					continue
				}
				m.executeMarks[p.HeroFID] = turns
				fs.Ctx.AddState(p.HeroFID, &activeState{Key: "玄关处决", Turns: turns})
				limit--
			}
			m.bubbleFor(s, fs, "execute")
		}
		if len(rows) > 0 {
			s.mechCastRows(fs, sess, tables, m, m.manaBurnCaster(fs), rows, nil, nil)
		}
	}
	// 护卫嘲讽：每 3 回合刷新一次，持续 2 回合。
	if m.has("taunt_guard") {
		for fid, n := range m.tauntRounds {
			if n <= 1 {
				delete(m.tauntRounds, fid)
				fs.Ctx.ClearTaunt(fid)
				fs.Ctx.ClearFlag(fid, FlagTaunted)
			} else {
				m.tauntRounds[fid] = n - 1
			}
		}
		if turn%int32(m.param("taunt_guard", "every", 3)) == 1 {
			s.mechApplyGuardTaunt(fs, m)
		}
	}
	// —— 第二批回合末：护主复活 / 假死复活 / 护甲喊话 / 模仿冷却 ——
	if m.has("guardian") && m.guardianBossID != 0 {
		boss := fs.enemyByID(m.guardianBossID)
		guardAlive := m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID)
		revivedNow := false
		if m.guardianPending > 0 && turn >= m.guardianPending {
			if boss != nil && boss.HP <= 0 && guardAlive &&
				m.guardianRevives < int(m.param("guardian", "max_revives", 2)) {
				m.guardianRevives++
				gain := int32(int64(boss.MaxHP) * m.param("guardian", "revive_percent", 100) / 100)
				if gain < 1 {
					gain = 1
				}
				s.mechCastRows(fs, sess, tables, m, m.guardianGuardID,
					[]EffectRow{{Target: boss.ID, Value: gain, Kind: "hp"}}, nil, nil)
				m.bubbleFor(s, fs, "guardian")
				revivedNow = true
			}
			m.guardianPending = 0
		}
		if boss != nil && boss.HP > 0 && guardAlive && !revivedNow {
			heal := int32(int64(boss.MaxHP) * m.param("guardian", "heal_pct", 5) / 100)
			if room := boss.MaxHP - boss.HP; heal > room {
				heal = room
			}
			if heal > 0 {
				s.mechCastRows(fs, sess, tables, m, m.guardianGuardID,
					[]EffectRow{{Target: boss.ID, Value: heal, Kind: "hp"}}, nil, nil)
			}
		}
	}
	if m.has("feign") && m.feignID != 0 && m.feignPending > 0 && turn >= m.feignPending {
		m.feignPending = 0
		if e := fs.enemyByID(m.feignID); e != nil && e.HP > 0 {
			need := int32(int64(e.MaxHP) * m.param("feign", "revive_pct", 50) / 100)
			gain := need - e.HP
			if gain > 0 {
				s.mechCastRows(fs, sess, tables, m, m.feignID,
					[]EffectRow{{Target: e.ID, Value: gain, Kind: "hp"}}, nil, nil)
			}
			m.bubbleFor(s, fs, "feign")
		}
	}
	if m.has("armor") && m.armorJustBroke {
		m.armorJustBroke = false
		m.bubbleFor(s, fs, "armor")
	}
	if m.has("mimic") {
		if m.mimicCD > 0 {
			m.mimicCD--
		}
		if m.mimicQueued != "" {
			m.mimicReady = m.mimicQueued
			m.mimicQueued = ""
		}
	}
	// 召唤献祭（设计 §8.3 summon）：回合末献祭存活召唤物（回血+加攻），
	// 再按 every 回合召 1 只（上限 max 只）。
	if m.has("summon") && m.summonID != 0 {
		if summoner := fs.enemyByID(m.summonID); summoner != nil && summoner.HP > 0 {
			alive := make([]int32, 0, len(m.summonedIDs))
			for _, id := range m.summonedIDs {
				if enemyAliveID(fs, id) {
					alive = append(alive, id)
				}
			}
			if len(alive) > 0 {
				rows := make([]EffectRow, 0, len(alive)+1)
				for _, id := range alive {
					if mo := fs.enemyByID(id); mo != nil && mo.HP > 0 {
						rows = append(rows, EffectRow{Target: id, Value: -mo.HP, Kind: "hp", Hit: true})
					}
				}
				heal := int32(int64(summoner.MaxHP)*m.param("summon", "heal_pct", 10)/100) * int32(len(alive))
				if room := summoner.MaxHP - summoner.HP; heal > room {
					heal = room
				}
				if heal > 0 {
					rows = append(rows, EffectRow{Target: summoner.ID, Value: heal, Kind: "hp"})
				}
				if len(rows) > 0 {
					s.mechCastRows(fs, sess, tables, m, summoner.ID, rows, nil, alive)
				}
				if m.summonBuffs < int(m.param("summon", "max", 2)) {
					atkPct := m.param("summon", "atk_pct", 20)
					m.summonBuffs++
					fs.Ctx.AddState(summoner.ID, &activeState{
						Key:   fmt.Sprintf("玄关献祭%d", m.summonBuffs),
						Attrs: map[string]int32{"iAttack": int32(int64(summoner.Attack) * atkPct / 100)},
					})
				}
				m.summonedIDs = nil
				m.bubbleFor(s, fs, "summon")
			}
			every := int32(m.param("summon", "every", 2))
			maxN := int(m.param("summon", "max", 2))
			if every > 0 && turn%every == 0 && len(m.summonedIDs) < maxN {
				if id := s.mechSummonMinion(fs, sess, tables, m, summoner); id != 0 {
					m.summonedIDs = append(m.summonedIDs, id)
				}
			}
		}
	}
	// 阶段变身（设计 §8.3 transform）：Boss 血量首次降到阈值以下进入二阶段。
	if m.has("transform") && m.transformBossID != 0 && !m.transformDone {
		if e := fs.enemyByID(m.transformBossID); e != nil && e.HP > 0 && e.MaxHP > 0 &&
			int64(e.HP)*100 <= int64(e.MaxHP)*m.param("transform", "hp_pct", 50) {
			m.transformDone = true
			spdPct := m.param("transform", "speed_pct", 30)
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关变身", Attrs: map[string]int32{
				"iSpeed": int32(int64(e.Order) * spdPct / 100),
			}})
			e.Name = "变身·" + e.Name
			m.transformSkill(fs, e)
			m.bubbleFor(s, fs, "transform")
		}
	}
}

// manaBurnCaster 选择一个存活敌人作为机制伤害的施法者（无则 0）。
func (m *xuanGuanMechRuntime) manaBurnCaster(fs *BattleState) int32 {
	for _, e := range fs.Enemies {
		if e != nil && e.HP > 0 {
			return e.ID
		}
	}
	return 0
}

// mechApplyGuardTaunt 护卫嘲讽全部存活玩家（写 TauntBy + FlagTaunted）。
func (s *Server) mechApplyGuardTaunt(fs *BattleState, m *xuanGuanMechRuntime) {
	if m == nil || m.guardID == 0 {
		return
	}
	g := fs.enemyByID(m.guardID)
	if g == nil || g.HP <= 0 {
		return
	}
	turns := int32(m.param("taunt_guard", "turns", 2))
	for _, uid := range fs.sortedPlayerUIDs() {
		p := fs.Players[uid]
		if p == nil || p.HP <= 0 {
			continue
		}
		fs.Ctx.SetTaunt(g.ID, p.HeroFID)
		fs.Ctx.SetFlag(p.HeroFID, FlagTaunted)
		m.tauntRounds[p.HeroFID] = turns
	}
	m.bubbleFor(s, fs, "taunt_guard")
}

// bubbleFor 触发时喊话（来源单位头顶）。
func (m *xuanGuanMechRuntime) bubbleFor(s *Server, fs *BattleState, id string) {
	if m == nil || !m.has(id) {
		return
	}
	for _, d := range m.defs {
		if d.ID == id && d.TriggerBubble != "" {
			src := m.sourceOf(id)
			if src == 0 {
				src = m.manaBurnCaster(fs)
			}
			if src != 0 {
				s.SendBattleSayAll(fs, src, d.TriggerBubble, 2)
			}
			return
		}
	}
}

// mechCastRows 以机制来源单位发一条数值计划（伤害/治疗/回蓝），自动补 15
// 百分比行。机制自身施法标记 reacting，防止 afterPlan 递归。
func (s *Server) mechCastRows(fs *BattleState, sess *session, tables *FightTables,
	m *xuanGuanMechRuntime, caster int32, rows []EffectRow, addons []AddonRow, dies []int32) {
	if fs == nil || sess == nil || len(rows) == 0 && len(addons) == 0 && len(dies) == 0 {
		return
	}
	if caster == 0 {
		caster = m.manaBurnCaster(fs)
	}
	if caster == 0 {
		return
	}
	force, order := int32(1), fightSelfOrder
	if f, o, ok := fs.Ctx.PositionOf(caster); ok {
		force, order = f, o
	}
	g := &ActionGroup{Rows: rows, Addons: addons, Dies: dies}
	// 15 属性行：按每个目标本组 hp/mp 行的合计值推算落库后的百分比。
	// mp 行同样要产 iMpPercent——否则玄关「法力燃烧」扣了蓝，头顶蓝条纹丝不动。
	hps := map[int32]int32{}
	mps := map[int32]int32{}
	for _, r := range rows {
		switch r.Kind {
		case "hp":
			hps[r.Target] += r.Value
		case "mp":
			mps[r.Target] += r.Value
		}
	}
	for t, d := range hps {
		hp, maxHP, ok := fs.Ctx.HPInfoOf(t)
		if !ok || maxHP <= 0 {
			continue
		}
		pctSum := int64(hp) + int64(d)
		if pctSum > int64(maxHP) {
			pctSum = int64(maxHP)
		}
		pct := battlePct(int32(pctSum), maxHP)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		g.Percents = append(g.Percents, PercentRow{Target: t, Prop: "iHpPercent", Value: pct})
	}
	for t, d := range mps {
		mp, maxMP, ok := fs.Ctx.MPInfoOf(t)
		if !ok || maxMP <= 0 {
			continue
		}
		pctSum := int64(mp) + int64(d)
		if pctSum > int64(maxMP) {
			pctSum = int64(maxMP)
		}
		pct := battlePct(int32(pctSum), maxMP)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		g.Percents = append(g.Percents, PercentRow{Target: t, Prop: "iMpPercent", Value: pct})
	}
	plan := &CastPlan{CasterID: caster, SkillID: enemyAttackSkillID,
		Force: force, Order: order, Groups: []ActionGroup{*g}}
	m.reacting = true
	defer func() { m.reacting = false }()
	s.castPlan(sess, plan, tables)
}

// flushTwinRevives 回合末执行同生共死复活（用户口径：回合结束后复活、原位）。
//
// 必须用 40「即时添加战士」重建实体，不能只发 4 加血：
// 客户端 action_quit_fight.main_process 执行 82 时会 del_fighter(target_id)，
// 把 fighter 从 _fighter_list 与场景中彻底删除（action_quit_fight.lua.dec:47）。
// 之后再对同一个 id 发「4 加血」，客户端查不到 fighter，静默丢弃——表现为
// 「服务端认为活着，客户端已魂飞魄散」（真机实证）。
//
// 40 会重建 scene_obj 与 prop_mgr（血量归零），所以 15 必须放在**下一个动作组**
// 刷血条：builder 组内铺序固定 15 先于 40，同组会让血条帧先到而被丢弃。
func (s *Server) flushTwinRevives(sess *session, tables *FightTables) {
	if s == nil || sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || len(m.twinPending) == 0 {
		return
	}
	// 按 fighter_id 升序，保证多只同时复活时帧序可复现。
	ids := make([]int32, 0, len(m.twinPending))
	for id := range m.twinPending {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		e := fs.enemyByID(id)
		if e == nil {
			continue
		}
		// 原位复活：取该敌开战时登记的 force/order（Ctx 站位表）。
		force, order := int32(2), e.Order
		if f, o, ok := fs.Ctx.PositionOf(id); ok {
			force, order = f, o
		}
		name := e.Name
		if name == "" {
			name = fmt.Sprintf("%d", id)
		}
		// 服务端状态先落地（后续 62/15 与客户端实体保持一致）。
		// HP/MP 都要恢复：下面 15 行按满值下发 iMp/iMpPercent，若只回 HP，
		// 会出现「客户端满蓝、服务端仍是死亡前法力」的双端分叉（H-5）。
		e.HP = e.MaxHP
		e.MP = e.MaxMP
		e.DeathTurn = 0
		pct := int32(100)
		if e.MaxHP > 0 {
			// 权威血量已置满（上一行 e.HP = e.MaxHP），百分比必须按它算；
			// 旧代码用 twinPending 的 gain，revive_percent≠100 时会与 iHp 打架。
			pct = battlePct(e.HP, e.MaxHP)
		}
		// 先补 62 添加战士：这是客户端**正式的单位登记入口**（独立 add_fighter
		// 命令，cmd_add_fighter 会 finish 自己推进队列）。只发 40 时实体挂在
		// cur_action.add_fighter_list 上，属于「动作组内临时附加」，与 62 的
		// 登记路径不同——真机表现为复活帧收到但实体不可见。
		s.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("62,%d,%s,%d,%d,%d,",
			id, name, force, order, e.Shape), true))
		plan := &CastPlan{
			Tick:     true,
			CasterID: id,
			SkillID:  tickShellSkillID,
			Force:    force,
			Order:    order,
			Groups: []ActionGroup{
				{AddFighters: []FighterRow{{
					FighterID: id, Name: name, Force: force, Order: order, ShapeID: e.Shape,
				}}},
				{Percents: []PercentRow{
					{Target: id, Prop: "iHpMax", Value: e.MaxHP},
					{Target: id, Prop: "iHp", Value: e.MaxHP},
					{Target: id, Prop: "iHpPercent", Value: pct},
					{Target: id, Prop: "iMpMax", Value: e.MaxMP},
					{Target: id, Prop: "iMp", Value: e.MaxMP},
					{Target: id, Prop: "iMpPercent", Value: 100},
				}},
			},
		}
		if !s.castPlan(sess, plan, tables) {
			// 组流失败：血量回滚，避免服务端"活着"而客户端没有实体。
			e.HP = 0
			log.Printf("xuanguan_mech: twin 复活帧下发失败 id=%d，回滚", id)
			continue
		}
		log.Printf("xuanguan_mech: twin 原位复活 id=%d hp=%d/%d force=%d order=%d",
			id, e.HP, e.MaxHP, force, order)
	}
	m.twinPending = map[int32]int32{}
}

// canFinish 存在待复活/假死时阻止胜利结算（设计 §9 CanFinishFight）。
func (m *xuanGuanMechRuntime) canFinish(fs *BattleState) bool {
	if m == nil {
		return true
	}
	if m.feignPending > 0 {
		return false // 假死期间继续战斗，等补刀或复活
	}
	if m.guardianPending > 0 && m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID) {
		return false // Boss 待复活且命匣仍在
	}
	// 同生共死（twin）：只要还有登记在案的待复活单位，本回合不能收场——
	// 它们会在回合末由 flushTwinRevives 原位重建实体。
	if len(m.twinPending) > 0 {
		return false
	}
	return true
}

// notePlayerHarmfulSkill 记录玩家上一个有害技能（模仿机制，设计 §8.2 mimic）：
// 只记录伤害/控制类，下回合由模仿者在敌方行动时尝试复制。
func (m *xuanGuanMechRuntime) notePlayerHarmfulSkill(skillID string) {
	if m == nil || !m.has("mimic") || m.mimicID == 0 || skillID == "" {
		return
	}
	data, err := LoadSkillData()
	if err != nil || data == nil {
		return
	}
	cat := enemySkillCategory(data, skillID)
	if cat != "damage" && cat != "control" {
		return
	}
	m.mimicQueued = skillID
}

// mimicCastPlan 模仿者复制玩家上一个有害技能（设计 §8.2 mimic）。返回 nil 表示
// 没有可复制技能、冷却中或目标不合法（本回合按普通 AI 行动）。
func (s *Server) mimicCastPlan(fs *BattleState, e *FightEnemy) *CastPlan {
	if fs == nil || fs.Ctx == nil || e == nil {
		return nil
	}
	m := fs.Ctx.Mech
	if m == nil || !m.has("mimic") || e.ID != m.mimicID || m.mimicCD > 0 || m.mimicReady == "" {
		return nil
	}
	sk := EnemySkill{ID: m.mimicReady}
	target, ok := s.enemySkillTarget(fs, e, sk)
	if !ok {
		return nil
	}
	return s.buildEnemySpellPlan(fs, e, target, sk)
}

// mechSummonMinion 召唤一只小怪（40 即时添加战士，复用分裂入场口径）：
// 血量按召唤者上限的 1/5、攻击减半，入场即参与存活判定与战斗。
func (s *Server) mechSummonMinion(fs *BattleState, sess *session, tables *FightTables,
	m *xuanGuanMechRuntime, summoner *FightEnemy) int32 {
	if fs == nil || sess == nil || summoner == nil {
		return 0
	}
	id := fs.nextSplitID()
	hp := summoner.MaxHP / 5
	if hp < 1 {
		hp = 1
	}
	order := int32(0)
	usedOrder := map[int32]bool{}
	for _, e := range fs.Enemies {
		if e != nil {
			usedOrder[e.Order] = true
		}
	}
	for _, cand := range []int32{12, 14, 13, 8, 18, 7} {
		if !usedOrder[cand] {
			order = cand
			break
		}
	}
	if order == 0 {
		order = 21
		for usedOrder[order] {
			order++
		}
	}
	// 外形按客户端名表取「傀儡娃娃」，与「献祭傀儡」名字一致（不沿用召唤者外形）。
	shape := int32(25002)
	if rules := LoadXuanGuanEnemyRules(); rules != nil {
		if id := xuanGuanMonsterShape("献祭傀儡", rules.MonsterAliases, nil, 0); id != 0 {
			shape = id
		}
	}
	ne := &FightEnemy{
		ID: id, Name: "献祭傀儡", Shape: shape,
		HP: hp, MaxHP: hp, Order: order,
		Attack: summoner.Attack / 2, Defence: summoner.Defence,
		Speed: summoner.Speed, Grade: summoner.Grade, Jingjie: summoner.Jingjie,
		Role: "damage",
	}
	fs.Enemies = append(fs.Enemies, ne)
	fs.Ctx.RegisterAt(id, UnitEnemy, 2, order)
	rows := []FighterRow{{FighterID: id, Name: ne.Name, Force: 2, Order: order, ShapeID: ne.Shape}}
	attrs := []PercentRow{
		{Target: id, Prop: "iHpMax", Value: hp},
		{Target: id, Prop: "iHp", Value: hp},
		{Target: id, Prop: "iHpPercent", Value: 100},
	}
	plan := &CastPlan{Tick: true, CasterID: summoner.ID, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{AddFighters: rows}, {Percents: attrs}}}
	if !s.castPlan(sess, plan, tables) {
		log.Printf("fight: 召唤物入场组流失败 summoner=%d", summoner.ID)
	}
	log.Printf("fight: 召唤献祭：%s 召出 %s(id=%d)", summoner.Name, ne.Name, id)
	return id
}

// transformSkill 阶段变身换技能组（设计 §8.3 transform）：从本层段技能池补 1 个
// 未拥有的高伤害技能。数据不可用时静默跳过，仅保留加速/护盾/改名表现。
func (m *xuanGuanMechRuntime) transformSkill(fs *BattleState, e *FightEnemy) {
	rules := LoadXuanGuanEnemyRules()
	data, err := LoadSkillData()
	if rules == nil || err != nil || data == nil || e == nil {
		return
	}
	seg := rules.segmentFor(m.level)
	if seg == nil {
		return
	}
	var pool []string
	if e.Faction != "" {
		for _, sch := range rules.Schools {
			if sch.Name == e.Faction {
				pool = humanEnemySkillPool(data, sch.ID, uint32(e.Grade))
				break
			}
		}
	} else if e.Race != "" {
		pool = SummonRaceSkillIDs(e.Race, uint32(seg.Jingjie))
	}
	if len(pool) == 0 {
		return
	}
	rng := rand.New(rand.NewSource(int64(m.level)*104729 + 5))
	for _, sk := range buildEnemySkills(data, pool, "damage", false, rng, e.Grade) {
		if sk.Category != "damage" || fs.enemySkillByID(e, sk.ID) != nil {
			continue
		}
		e.Skills = append(e.Skills, sk)
		return
	}
}
