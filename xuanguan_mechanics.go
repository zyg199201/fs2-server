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
	"fs2server/internal/assets"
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
		raw, err := assets.EmbedAll.ReadFile("embed/data/xuanguan_mechanics.json")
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

// xuanGuanStallProne 该机制是否「可能把战斗拖成打不完」：复活/假死/血线锁
// 都会让敌方在玩家火力已经打空后仍留在场上（设计 §7.3）。
func xuanGuanStallProne(id string) bool {
	switch id {
	case "twin", "guardian", "feign", "hp_lock":
		return true
	}
	return false
}

// xuanGuanStallTimer 该机制是否是反拖时间计时器（设计 §7.3 指定的两个解）。
func xuanGuanStallTimer(id string) bool { return id == "enrage" || id == "bomb" }

// xuanGuanPickCandidate 在首批机制中按层种子抽一个，排除 exclude 与同 tag。
func xuanGuanPickCandidate(f *XuanGuanMechanicsFile, level int32, exclude map[string]bool, tag string) *XuanGuanMechanicDef {
	return xuanGuanPickCandidateFiltered(f, level, exclude, tag, nil)
}

// xuanGuanPickCandidateFiltered 同 xuanGuanPickCandidate，另加一个候选过滤器
// （allow 为 nil 时不额外过滤）。抽签种子含候选数量，改动过滤会改变具体抽中
// 的机制，但同一版本内仍完全确定。
func xuanGuanPickCandidateFiltered(f *XuanGuanMechanicsFile, level int32, exclude map[string]bool, tag string, allow func(XuanGuanMechanicDef) bool) *XuanGuanMechanicDef {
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
		if allow != nil && !allow(d) {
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
		// 单机制层保持原抽签结果不变（第 21 层的 twin 是既有真机内容，改动会让
		// 老录像/回归断言失效）；复活类机制自身都有复活次数上限，单放不会无限拖。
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
	var second *XuanGuanMechanicDef
	if xuanGuanStallProne(first.ID) {
		// 设计 §7.3：带复活/假死/血线锁的层，第二个机制必须是狂暴计时或
		// 倒计时自爆，否则玩家清完护卫后可能被无限拖住。避重把两个计时器都
		// 排除时放开避重，只保留「不与主机制同 tag / 不同机制」的硬约束。
		second = xuanGuanPickCandidateFiltered(f, level, exclude, first.Tag,
			func(d XuanGuanMechanicDef) bool { return xuanGuanStallTimer(d.ID) })
		if second == nil {
			second = xuanGuanPickCandidateFiltered(f, level, map[string]bool{first.ID: true}, first.Tag,
				func(d XuanGuanMechanicDef) bool { return xuanGuanStallTimer(d.ID) })
		}
	} else {
		// 主机制不是计时器时，第二机制不接受复活类：否则这层同样缺反拖时间解。
		second = xuanGuanPickCandidateFiltered(f, level, exclude, first.Tag,
			func(d XuanGuanMechanicDef) bool { return !xuanGuanStallProne(d.ID) })
	}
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
			// 不能退回「全部存活」：Boss 已被护主/血线锁/转移预留，把 Boss 拉进
			// 同生共死会让两套复活互相打架（同一单位被两个分支各重建一次），
			// 宁可不生效也不叠机制。
			log.Printf("xuanguan_mech: 同生共死可用单位不足 2 只（level=%d），放弃链接", m.level)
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
func (svc *XuanGuanService) xuanGuanBattleStart(fs *BattleState) {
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
		svc.Shajie().SendBattleSays(fs, src, msgs, 3)
	}
	// 护卫嘲讽从第 1 回合起生效（每 3 回合续 2 回合）。
	if m.has("taunt_guard") {
		svc.mechApplyGuardTaunt(fs, m)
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
			if cur, pct, ok := e.hpAfter(m.transferGuardID, -int32(moved)); ok {
				e.g.Rows = append(e.g.Rows, EffectRow{Target: m.transferGuardID, Value: -int32(moved), Kind: "hp", Hit: true})
				e.g.Percents = appendHPWire(e.g.Percents, m.transferGuardID, cur, pct)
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
	// 兜底：配表只给了 1 个（甚至 0 个）非 Boss 单位时，按「现有护卫全清即解锁」，
	// 否则 20% 档永远达不到 dead>=2，Boss 会被永久锁在残血，战斗收不了场。
	need := 2
	if len(m.hpLockGuards) < need {
		need = len(m.hpLockGuards)
	}
	if dead >= need {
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
