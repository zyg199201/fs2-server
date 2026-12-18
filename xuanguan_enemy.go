package fs2server

// xuanguan_enemy.go —— 无极玄关敌方职业化生成（2026-12-06 设计）。
//
// 规则数据源：embed/data/xuanguan_enemy_rules.json（5 境界 × 20 层）。
// 同一层使用固定种子，因此阵容/身份/定位/技能对所有人、所有时间一致；
// 属性按层在段内线性插值。规则缺失/非法时 buildXuanGuanEnemies 回退旧逻辑。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	dungeoncfg "fs2server/internal/dungeon"
	skillpkg "fs2server/internal/skill"
	"io/fs"
	"log"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// XuanGuanMobRule 怪物/人形的名字与人数区间。
type XuanGuanMobRule struct {
	Names []string `json:"names"`
	Count [2]int32 `json:"count"`
}

// XuanGuanEnemySegment 一个境界段（20 层）。
type XuanGuanEnemySegment struct {
	Jingjie   int32           `json:"jingjie"`
	Name      string          `json:"name"`
	From      int32           `json:"from"`
	To        int32           `json:"to"`
	HP        [2]int32        `json:"hp"`
	Attack    [2]int32        `json:"attack"`
	Defence   [2]int32        `json:"defence"`
	Speed     [2]int32        `json:"speed"`
	Qiang     [2]int32        `json:"qiang"`
	Kang      [2]int32        `json:"kang"`
	Mingzhong [2]int32        `json:"mingzhong"`
	MP        [2]int32        `json:"mp"`
	Grade     [2]int32        `json:"grade"`
	SkillReq  int32           `json:"skill_req"`
	Monsters  XuanGuanMobRule `json:"monsters"`
	Humans    XuanGuanMobRule `json:"humans"`
}

// XuanGuanSchoolRule 门派 id + 名称。
type XuanGuanSchoolRule struct {
	ID   int32  `json:"id"`
	Name string `json:"name"`
}

// XuanGuanBossRule 首领规则。
type XuanGuanBossRule struct {
	Every  int32   `json:"every"`
	Scale  float64 `json:"scale"`
	Skills int     `json:"skills"`
	Name   string  `json:"name"`
}

// XuanGuanHumanRule 人形通用身份。
type XuanGuanHumanRule struct {
	Name   string  `json:"name"`
	Shapes []int32 `json:"shapes"`
}

// XuanGuanEnemyRules 玄关敌方规则顶层配置。
type XuanGuanEnemyRules struct {
	Version       int                    `json:"version"`
	Segments      []XuanGuanEnemySegment `json:"segments"`
	Races         []string               `json:"races"`
	Schools       []XuanGuanSchoolRule   `json:"schools"`
	RoleRatio     map[string]int32       `json:"role_ratio"`
	Boss          XuanGuanBossRule       `json:"boss"`
	Human         XuanGuanHumanRule      `json:"human"`
	MonsterShapes []int32                `json:"monster_shapes"`
	// MonsterAliases 机制/关卡怪物名 → 客户端角色名（info_character_name）：
	// 名字与客户端对不上时（如山贼→绿林山贼）指定正确外形，避免形象错配。
	MonsterAliases map[string]string `json:"monster_aliases"`
}

var (
	xuanGuanEnemyRulesOnce sync.Once
	xuanGuanEnemyRules     *XuanGuanEnemyRules
)

// LoadXuanGuanEnemyRules 加载玄关敌方规则（单例）。失败返回 nil，由调用方回退旧逻辑。
func LoadXuanGuanEnemyRules() *XuanGuanEnemyRules {
	xuanGuanEnemyRulesOnce.Do(func() {
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/xuanguan_enemy_rules.json")
		if err != nil {
			log.Printf("xuanguan: 敌方规则读取失败，回退旧逻辑: %v", err)
			return
		}
		var rules XuanGuanEnemyRules
		if err := json.Unmarshal(raw, &rules); err != nil {
			log.Printf("xuanguan: 敌方规则解析失败，回退旧逻辑: %v", err)
			return
		}
		if err := rules.validate(); err != nil {
			log.Printf("xuanguan: 敌方规则校验失败，回退旧逻辑: %v", err)
			return
		}
		xuanGuanEnemyRules = &rules
	})
	return xuanGuanEnemyRules
}

func (r *XuanGuanEnemyRules) validate() error {
	if len(r.Segments) == 0 {
		return fmt.Errorf("segments 为空")
	}
	for i := range r.Segments {
		s := &r.Segments[i]
		if s.From <= 0 || s.To < s.From || s.Jingjie <= 0 {
			return fmt.Errorf("第 %d 段区间非法 (%d-%d)", i+1, s.From, s.To)
		}
		if len(s.Monsters.Names) == 0 && (s.Monsters.Count[0] > 0 || s.Monsters.Count[1] > 0) {
			return fmt.Errorf("第 %d 段有怪物人数但 names 为空", i+1)
		}
		if s.HP[0] <= 0 || s.HP[1] < s.HP[0] || s.Attack[0] < 0 || s.Grade[1] < s.Grade[0] {
			return fmt.Errorf("第 %d 段属性曲线非法", i+1)
		}
	}
	if len(r.Schools) == 0 || len(r.Races) == 0 || len(r.Human.Shapes) == 0 {
		return fmt.Errorf("schools/races/human.shapes 不能为空")
	}
	if r.Boss.Every <= 0 || r.Boss.Scale <= 0 {
		return fmt.Errorf("boss 规则非法")
	}
	if len(r.MonsterShapes) == 0 {
		return fmt.Errorf("monster_shapes 为空")
	}
	return nil
}

// segmentFor 查层号所属段。
func (r *XuanGuanEnemyRules) segmentFor(level int32) *XuanGuanEnemySegment {
	for i := range r.Segments {
		if level >= r.Segments[i].From && level <= r.Segments[i].To {
			return &r.Segments[i]
		}
	}
	return nil
}

// lerp 段内线性插值（设计 §3：value = round(a + (b-a)*t)）。
func lerp(a, b int32, from, to, level int32) int32 {
	if to <= from {
		return a
	}
	t := float64(level-from) / float64(to-from)
	return int32(float64(a) + float64(b-a)*t + 0.5)
}

// pickCount 在区间内用固定种子取人数（含端点）。
func pickCount(rng *rand.Rand, r [2]int32) int {
	lo, hi := r[0], r[1]
	if hi < lo {
		lo, hi = hi, lo
	}
	if hi <= 0 {
		return 0
	}
	if lo < 0 {
		lo = 0
	}
	return int(lo) + rng.Intn(int(hi-lo+1))
}

// enemyPlan 一只待生成单位的身份计划。
type enemyPlan struct {
	human bool
	boss  bool
	mob   int // 怪物序号（名字/外形循环用）
}

// xuanGuanOrders 按敌方数量返回紧凑站位（设计 §5，全部落在 3×3 区域）：
// 1→13；2→13,8；3→13,8,12；4→13,8,12,14；5→13,8,18,12,14。
func xuanGuanOrders(n int) []int32 {
	switch n {
	case 1:
		return []int32{13}
	case 2:
		return []int32{13, 8}
	case 3:
		return []int32{13, 8, 12}
	case 4:
		return []int32{13, 8, 12, 14}
	default:
		return []int32{13, 8, 18, 12, 14}
	}
}

// ---------- 客户端角色名表：保证怪物外形与名字一致 ----------

var (
	xuanGuanCharNamesOnce sync.Once
	xuanGuanCharNames     map[string]int32 // 客户端显示名 → res_id
)

// clientCharacterNameRe 匹配 info_character_name.lua.dec 的
// [id] = { name = TEXT("...") }。
var clientCharacterNameRe = regexp.MustCompile(`\[(\d+)\]\s*=\s*\{\s*name\s*=\s*TEXT\("([^"]+)"\)`)

// LoadClientCharacterNames 解析客户端角色名表（名字 → res_id）。同名取最小 id，
// 保证确定性。解析失败返回 nil，调用方回退规则外形池。
func LoadClientCharacterNames() map[string]int32 {
	xuanGuanCharNamesOnce.Do(func() {
		raw, err := assets.EmbedAll.ReadFile("embed/info/info_character_name.lua.dec")
		if err != nil {
			log.Printf("xuanguan: 客户端角色名表读取失败: %v", err)
			return
		}
		type pair struct {
			id   int32
			name string
		}
		list := make([]pair, 0, 128)
		for _, m := range clientCharacterNameRe.FindAllSubmatch(raw, -1) {
			id, err := strconv.Atoi(string(m[1]))
			if err != nil {
				continue
			}
			list = append(list, pair{int32(id), string(m[2])})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
		xuanGuanCharNames = make(map[string]int32, len(list))
		for _, p := range list {
			if _, ok := xuanGuanCharNames[p.name]; !ok {
				xuanGuanCharNames[p.name] = p.id
			}
		}
		log.Printf("xuanguan: 客户端角色名表载入 %d 条", len(xuanGuanCharNames))
	})
	return xuanGuanCharNames
}

// xuanGuanClientShapeExists 判断 res_id 是否为客户端真实存在的角色外形。
func xuanGuanClientShapeExists(id int32) bool {
	names := LoadClientCharacterNames()
	if names == nil {
		return true // 名表不可用时不做过滤，保持旧行为
	}
	for _, v := range names {
		if v == id {
			return true
		}
	}
	return false
}

// xuanGuanMonsterShape 按名字解析客户端外形：精确名 → 别名 → 兜底池。兜底池
// 只取客户端真实存在的角色 id，避免点出空模型或与名字完全无关的形象。
func xuanGuanMonsterShape(name string, aliases map[string]string, fallback []int32, idx int) int32 {
	names := LoadClientCharacterNames()
	if names != nil {
		if id, ok := names[name]; ok {
			return id
		}
		if alias := aliases[name]; alias != "" {
			if id, ok := names[alias]; ok {
				return id
			}
		}
		// 语义近似（如 山贼→绿林山贼）：取包含关系里 res_id 最小的一个，保证确定性。
		if len(name) >= 2 {
			best := int32(0)
			for cn, id := range names {
				if strings.Contains(cn, name) || strings.Contains(name, cn) {
					if best == 0 || id < best {
						best = id
					}
				}
			}
			if best != 0 {
				log.Printf("xuanguan: 怪物名 %q 近似匹配客户端角色外形 %d", name, best)
				return best
			}
		}
	}
	valid := make([]int32, 0, len(fallback))
	for _, id := range fallback {
		if xuanGuanClientShapeExists(id) {
			valid = append(valid, id)
		}
	}
	if len(valid) > 0 {
		pick := valid[idx%len(valid)]
		log.Printf("xuanguan: 怪物名 %q 未匹配客户端角色名，回退外形 %d", name, pick)
		return pick
	}
	return 0
}

// xuanGuanValidShapes 过滤出客户端真实存在的外形；全不合法时回退原列表。
func xuanGuanValidShapes(shapes []int32) []int32 {
	valid := make([]int32, 0, len(shapes))
	for _, id := range shapes {
		if xuanGuanClientShapeExists(id) {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return shapes
	}
	return valid
}

// buildXuanGuanEnemiesProfession 按规则生成玄关敌人；规则不可用时返回 nil。
func buildXuanGuanEnemiesProfession(lvl *dungeoncfg.XuanGuanLevelConfig) []*FightEnemy {
	rules := LoadXuanGuanEnemyRules()
	if rules == nil || lvl == nil {
		return nil
	}
	seg := rules.segmentFor(lvl.Level)
	if seg == nil {
		return nil
	}
	data, _ := skillpkg.LoadSkillData()
	rng := rand.New(rand.NewSource(int64(lvl.Level)*7919 + 17))

	// ① 组队（设计 §6.1）：每层数量取自 xuanguan_config.json 的 monster_count
	// （钳制 2~5），人形数量由规则文件 humans 决定并从后往前替换。
	total := int(lvl.MonsterCount)
	if total <= 0 {
		total = pickCount(rng, seg.Monsters.Count)
	}
	if total < 2 {
		total = 2
	}
	if total > 5 {
		total = 5
	}
	// 机制需要的阵容下限（设计 §8.2）：血线锁至少 Boss + 2 护卫；
	// 同生共死/护主复活至少 2 只。同生共死与「预留 Boss」的机制（护主/转移）
	// 同层时，Boss 与命匣/替身都不能参与链接，需要再多 2 只，否则链接只能作废。
	if defs := SelectXuanGuanMechanics(lvl.Level); len(defs) > 0 {
		hasTwin, hasBossAnchor := false, false
		for _, d := range defs {
			switch d.ID {
			case "hp_lock":
				if total < 3 {
					total = 3
				}
			case "twin":
				hasTwin = true
				if total < 2 {
					total = 2
				}
			case "guardian":
				hasBossAnchor = true
				if total < 2 {
					total = 2
				}
			case "transfer":
				hasBossAnchor = true
			}
		}
		if hasTwin && hasBossAnchor && total < 4 {
			total = 4
		}
	}
	humN := pickCount(rng, seg.Humans.Count)
	if humN < 0 {
		humN = 0
	}
	if humN > total {
		humN = total
	}
	mobN := total - humN
	plans := make([]enemyPlan, 0, total)
	for i := 0; i < mobN; i++ {
		plans = append(plans, enemyPlan{mob: i})
	}
	for i := 0; i < humN; i++ {
		plans = append(plans, enemyPlan{human: true})
	}
	// ② 首领层（设计 §6.2）：有人形→替换最后一个人形；纯怪物→把最后一只
	// 怪物位改为人形首领。
	if rules.Boss.Every > 0 && lvl.Level%rules.Boss.Every == 0 {
		idx := -1
		for i := len(plans) - 1; i >= 0; i-- {
			if plans[i].human {
				idx = i
				break
			}
		}
		if idx < 0 {
			idx = len(plans) - 1
		}
		plans[idx].human = true
		plans[idx].boss = true
	}

	// ③ 属性插值（首领 ×scale）。
	hp := lerp(seg.HP[0], seg.HP[1], seg.From, seg.To, lvl.Level)
	atk := lerp(seg.Attack[0], seg.Attack[1], seg.From, seg.To, lvl.Level)
	def := lerp(seg.Defence[0], seg.Defence[1], seg.From, seg.To, lvl.Level)
	spd := lerp(seg.Speed[0], seg.Speed[1], seg.From, seg.To, lvl.Level)
	qiang := lerp(seg.Qiang[0], seg.Qiang[1], seg.From, seg.To, lvl.Level)
	kang := lerp(seg.Kang[0], seg.Kang[1], seg.From, seg.To, lvl.Level)
	ming := lerp(seg.Mingzhong[0], seg.Mingzhong[1], seg.From, seg.To, lvl.Level)
	mp := lerp(seg.MP[0], seg.MP[1], seg.From, seg.To, lvl.Level)
	grade := lerp(seg.Grade[0], seg.Grade[1], seg.From, seg.To, lvl.Level)

	// ④ 定位：先按权重随机，再保证至少 1 个 damage（设计 §6.2）。
	roles := make([]string, len(plans))
	hasDamage := false
	for i := range plans {
		roles[i] = rollEnemyRole(rng, rules.RoleRatio)
		if roles[i] == "damage" {
			hasDamage = true
		}
	}
	if !hasDamage {
		roles[0] = "damage"
	}

	// 站位与怪物名池（设计 §5/§6）：按数量取紧凑站位；怪物名优先读每层配置，
	// 缺失时回退规则段名池。名字→外形稳定映射，同一层重打完全一致。
	orders := xuanGuanOrders(len(plans))
	mobNames := lvl.Monsters
	if len(mobNames) == 0 {
		mobNames = seg.Monsters.Names
	}
	if len(mobNames) == 0 {
		mobNames = []string{"妖怪"}
	}
	// 人形外形只取客户端真实存在的角色 id（旧配置 10009~10012 无对应模型）。
	humanShapes := xuanGuanValidShapes(rules.Human.Shapes)

	enemies := make([]*FightEnemy, 0, len(plans))
	for i, p := range plans {
		e := &FightEnemy{
			ID:        fightEnemyBase + int32(i),
			Order:     orders[i],
			HP:        hp,
			MaxHP:     hp,
			MP:        mp,
			MaxMP:     mp,
			Attack:    atk,
			Defence:   def,
			Speed:     spd,
			Mingzhong: ming,
			Grade:     grade,
			Jingjie:   seg.Jingjie,
			Role:      roles[i],
			Qiang: map[string]int32{
				"iQianghuo": qiang, "iQiangshui": qiang,
				"iQiangfeng": qiang, "iQiangdi": qiang,
			},
			Kangxing: map[string]int32{
				"iFashuKangxing": kang, "iKanghuo": kang,
				"iKangshui": kang, "iKangfeng": kang, "iKangdi": kang,
			},
		}
		if p.boss {
			scale := func(v int32) int32 { return int32(float64(v)*rules.Boss.Scale + 0.5) }
			e.HP, e.MaxHP = scale(hp), scale(hp)
			e.MP, e.MaxMP = scale(mp), scale(mp)
			e.Attack, e.Defence, e.Speed = scale(atk), scale(def), scale(spd)
			e.Mingzhong, e.Grade = scale(ming), scale(grade)
			for k, v := range e.Qiang {
				e.Qiang[k] = scale(v)
			}
			for k, v := range e.Kangxing {
				e.Kangxing[k] = scale(v)
			}
		}

		// ⑤ 身份 + 技能池（设计 §6.3/§7）。
		var pool []string
		if p.human {
			sch := rules.Schools[rng.Intn(len(rules.Schools))]
			e.Faction = sch.Name
			e.Name = rules.Human.Name
			if p.boss {
				e.Name = "首领·" + rules.Boss.Name
			}
			if len(humanShapes) > 0 {
				e.Shape = humanShapes[rng.Intn(len(humanShapes))]
			}
			pool = humanEnemySkillPool(data, sch.ID, uint32(e.Grade))
		} else {
			nameIdx := p.mob % len(mobNames)
			e.Name = mobNames[nameIdx]
			// 外形按客户端角色名表解析（精确名/别名），不再按数组下标乱配。
			e.Shape = xuanGuanMonsterShape(e.Name, rules.MonsterAliases, rules.MonsterShapes, nameIdx)
			e.Race = rules.Races[rng.Intn(len(rules.Races))]
			pool = SummonRaceSkillIDs(e.Race, uint32(seg.Jingjie))
		}
		skillCount := 3
		if p.boss {
			skillCount = rules.Boss.Skills
			if skillCount <= 0 {
				skillCount = 4
			}
		}
		skills := buildEnemySkills(data, pool, e.Role, p.boss, rng, e.Grade)
		if len(skills) > skillCount {
			skills = skills[:skillCount]
		}
		e.Skills = skills
		enemies = append(enemies, e)
	}
	return enemies
}

// rollEnemyRole 按 role_ratio 加权随机定位（缺失时退化为 damage）。
func rollEnemyRole(rng *rand.Rand, ratio map[string]int32) string {
	total := int32(0)
	for _, w := range ratio {
		if w > 0 {
			total += w
		}
	}
	if total <= 0 {
		return "damage"
	}
	r := rng.Int31n(total)
	for _, key := range []string{"damage", "control", "support"} {
		w := ratio[key]
		if w <= 0 {
			continue
		}
		if r < w {
			return key
		}
		r -= w
	}
	return "damage"
}

// enemySkillGroupSpec 敌方技能组级目标声明（与 buildEnemySpellPlan 同口径）：
// 组审核 target 优先，缺失用 scope 范围回退；再缺失时按效果声明推断阵营
// （治疗/增益的 ally/self 不能被当成敌对，否则 AI 会选玩家做中心），最后
// 才按敌方点选单体兜底。
func enemySkillGroupSpec(data *skillpkg.SkillDataFile, info *skillpkg.SkillData, skillID string) *targetSpec {
	if data != nil {
		if gd := data.GroupOf(skillID); gd != nil {
			if s := parseTargetSpec(gd.Target); s != nil {
				return s
			}
		}
	}
	if s := scopeTargetSpec(info); s != nil {
		return s
	}
	// 效果声明推断（普渡 6411：scope=TARGET_SIDE_SELF，target=None，
	// effect_defs heal side=ally）。旧的默认敌对会让 AI 选中玩家，翻转后
	// ally→enemy 的单体落点仍用玩家坐标，导致「敌方治疗治到玩家」。
	if data != nil {
		side, sel := "", ""
		for _, d := range data.EffectDefsOf(skillID) {
			s := parseTargetSpec(mapOf(d.Params["target"]))
			if s == nil || s.Side == "" {
				continue
			}
			if s.Side == "enemy" { // 有敌对效果时按敌对取中心
				return &targetSpec{Side: "enemy", Selector: s.Selector}
			}
			if side == "" {
				side, sel = s.Side, s.Selector
			}
		}
		if side != "" {
			return &targetSpec{Side: side, Selector: sel}
		}
	}
	// scope 自称 SELF（TARGET_SIDE_SELF）但没有任何效果目标声明：按友方单体。
	if info != nil && strings.Contains(strings.ToUpper(info.Scope), "SELF") {
		return &targetSpec{Side: "ally", Selector: "single"}
	}
	return &targetSpec{Side: "enemy", Selector: "single"}
}

// enemySkillTargetMode 按技能组目标（翻转前的声明视角）判断 AI 需要哪类目标：
// hostile=true 需要玩家/灵兽目标（含嘲讽改向）；needCenter 表示单体/范围/排序
// 需要一个中心单位（全体固定目标不需要）。
func enemySkillTargetMode(spec *targetSpec) (hostile, needCenter bool) {
	side, sel := "enemy", "single"
	if spec != nil {
		if spec.Side != "" {
			side = spec.Side
		}
		if spec.Selector != "" {
			sel = spec.Selector
		}
	}
	hostile = side == "enemy"
	if side == "self" {
		return false, false // self 目标以施法者为落点，不需要额外中心
	}
	switch sel {
	case "single", "area", "sort":
		needCenter = true
	}
	return
}

// enemyLowestHPPeer 友方目标选择（设计 §4.3）：存活友军中血量百分比最低者，
// 同比例按 fighter_id 升序稳定取。包含施法者自身（自愈合法）。
func (fs *BattleState) enemyLowestHPPeer(self *FightEnemy) int32 {
	best := int32(0)
	bestRatio := int64(1 << 62)
	for _, e := range fs.Enemies {
		if e.HP <= 0 {
			continue
		}
		max := e.MaxHP
		if max <= 0 {
			max = 1
		}
		r := int64(e.HP) * 100000 / int64(max)
		if self != nil && e.ID == self.ID {
			// 自身参与比较，但同比例时优先选自己（自愈/自增益语义）。
			if r <= bestRatio {
				best, bestRatio = e.ID, r
			}
			continue
		}
		if r < bestRatio || (r == bestRatio && e.ID < best) {
			best, bestRatio = e.ID, r
		}
	}
	return best
}

// enemySkillTarget 为一次敌方施法选目标（设计 §4.3）：先选技、再按技能组目标
// 决定目标类型。敌对技能走 enemyPickTarget（嘲讽优先）；友方单体选残血友军；
// self/全体不需要玩家目标，以施法者为落点。ok=false 表示没有合法目标（空过）。
func (svc *XuanGuanService) enemySkillTarget(fs *BattleState, e *FightEnemy, sk EnemySkill) (int32, bool) {
	data, _ := skillpkg.LoadSkillData()
	info := data.ByID[sk.ID]
	spec := enemySkillGroupSpec(data, info, sk.ID)
	hostile, needCenter := enemySkillTargetMode(spec)
	if hostile {
		t := svc.Fight().enemyPickTarget(fs, e.ID)
		return t, t != 0
	}
	side := "ally"
	if spec != nil && spec.Side == "self" {
		side = "self"
	}
	if side == "self" {
		return e.ID, true
	}
	if needCenter {
		if t := fs.enemyLowestHPPeer(e); t != 0 {
			return t, true
		}
	}
	return e.ID, true
}

// ---------- 敌方技能冷却（BattleState 方法） ----------

// enemySkillCDLeft 查询敌方技能剩余冷却。
func (fs *BattleState) enemySkillCDLeft(fid int32, skillID string) int {
	if fs == nil || fs.enemyCD == nil {
		return 0
	}
	return fs.enemyCD[fid][skillID]
}

// setEnemySkillCD 设置敌方技能冷却（回合数最小 1）。
func (fs *BattleState) setEnemySkillCD(fid int32, skillID string, cd int) {
	if fs == nil || skillID == "" {
		return
	}
	if cd < 1 {
		cd = 1
	}
	if fs.enemyCD == nil {
		fs.enemyCD = map[int32]map[string]int{}
	}
	if fs.enemyCD[fid] == nil {
		fs.enemyCD[fid] = map[string]int{}
	}
	fs.enemyCD[fid][skillID] = cd
}

// tickEnemyCDs 回合结束全体敌方技能冷却递减 1（最低 0）。
func (fs *BattleState) tickEnemyCDs() {
	for fid, m := range fs.enemyCD {
		for sid, left := range m {
			if left <= 1 {
				delete(m, sid)
				continue
			}
			m[sid] = left - 1
		}
		if len(m) == 0 {
			delete(fs.enemyCD, fid)
		}
	}
}

// enemySkillWeight AI 选技权重（设计 §8.3）。
func enemySkillWeight(category string) int {
	switch category {
	case "control":
		return 30
	case "support":
		return 10
	default:
		return 60
	}
}

// enemySkillByID 在敌人技能组中按 id 取技能（蓄力释放用）。
func (fs *BattleState) enemySkillByID(e *FightEnemy, id string) *EnemySkill {
	if e == nil {
		return nil
	}
	for i := range e.Skills {
		if e.Skills[i].ID == id {
			return &e.Skills[i]
		}
	}
	return nil
}

// enemySelfLowHP 自身血量百分比低于阈值（设计 §4.6.3 自愈优先级）。
func enemySelfLowHP(e *FightEnemy, pct int32) bool {
	if e == nil || e.MaxHP <= 0 || e.HP <= 0 {
		return false
	}
	return int64(e.HP)*100 < int64(e.MaxHP)*int64(pct)
}

// enemyAnyAllyLowHP 任一存活友军（含自身）血量百分比低于阈值。
func (fs *BattleState) enemyAnyAllyLowHP(pct int32) bool {
	for _, e := range fs.Enemies {
		if enemySelfLowHP(e, pct) {
			return true
		}
	}
	return false
}

// enemyCandsConsume 候选技能中是否存在消耗指定状态的技能（连招配对判定）。
func enemyCandsConsume(cands []*EnemySkill, state string) bool {
	for _, sk := range cands {
		for _, st := range sk.ConsumesStates {
			if st == state {
				return true
			}
		}
	}
	return false
}

// allHeroesControlled 全部存活英雄是否都被控制（控制技能降权用）。
func (fs *BattleState) allHeroesControlled() bool {
	hs := fs.aliveHeroes()
	if len(hs) == 0 {
		return false
	}
	for _, fid := range hs {
		if !fs.Ctx.HasFlag(fid, FlagNoAct) {
			return false
		}
	}
	return true
}

// chooseEnemySkill 敌方 AI 选技（设计 §4.6.3/§4.6.4）：按优先级选——
//  1. 正在蓄力：释放蓄力技（由 enemyTurn 单独处理，不走这里）；
//  2. 自身已有可消耗状态：使用消耗技能（祭剑→战击）；
//  3. 自身残血：自愈；
//  4. 友军残血：治疗友军；
//  5. 拥有授予+消耗连招且都可用：先授予状态；
//  6. 状态已存在且技能只会重复授予：跳过；
//  7. 蓄力技优先（未在蓄力时）；
//  8. 其余按定位权重随机。
//
// 控制技能在玩家已全部被控时降权。无候选返回 nil（走普攻）。
func (svc *XuanGuanService) chooseEnemySkill(fs *BattleState, e *FightEnemy) *EnemySkill {
	if fs == nil || e == nil || len(e.Skills) == 0 {
		return nil
	}
	data, _ := skillpkg.LoadSkillData()
	cands := make([]*EnemySkill, 0, len(e.Skills))
	for i := range e.Skills {
		sk := &e.Skills[i]
		if fs.enemySkillCDLeft(e.ID, sk.ID) > 0 {
			continue
		}
		if e.MP < sk.MPNeed {
			continue
		}
		if fs.Ctx != nil && fs.Ctx.HasState(e.ID, "残废") && skillIsPhysical(data, sk.ID) {
			continue
		}
		cands = append(cands, sk)
	}
	if len(cands) == 0 {
		return nil
	}
	hasState := func(st string) bool {
		return fs.Ctx != nil && fs.Ctx.HasState(e.ID, st)
	}
	// ② 消耗型连招：自身已有对应状态时立即使用消耗技能。
	for _, sk := range cands {
		for _, st := range sk.ConsumesStates {
			if hasState(st) {
				return sk
			}
		}
	}
	// ③ 自身残血自愈。
	if enemySelfLowHP(e, 50) {
		for _, sk := range cands {
			if sk.Heal {
				return sk
			}
		}
	}
	// ④ 友军残血治疗。
	if fs.enemyAnyAllyLowHP(50) {
		for _, sk := range cands {
			if sk.Heal {
				return sk
			}
		}
	}
	// ⑤ 授予状态优先：存在对应消耗技能且自身尚未持有该状态。
	for _, sk := range cands {
		for _, st := range sk.GrantsStates {
			if !hasState(st) && enemyCandsConsume(cands, st) {
				return sk
			}
		}
	}
	// ⑥ 跳过只会重复授予已有状态的纯增益技能。
	usable := make([]*EnemySkill, 0, len(cands))
	for _, sk := range cands {
		if len(sk.GrantsStates) == 0 {
			usable = append(usable, sk)
			continue
		}
		dup := true
		for _, st := range sk.GrantsStates {
			if !hasState(st) {
				dup = false
				break
			}
		}
		if !dup {
			usable = append(usable, sk)
		}
	}
	if len(usable) == 0 {
		return nil // 全部纯增益且状态已存在：回落普攻（不空过）
	}
	// ⑦ 蓄力技偏好：未在蓄力时优先起手蓄力。
	if e.ChargingSkill == "" {
		for _, sk := range usable {
			if sk.Xuli > 0 {
				return sk
			}
		}
	}
	// ⑧ 定位权重随机。
	weights := make([]int, len(usable))
	total := 0
	for i, sk := range usable {
		w := enemySkillWeight(sk.Category)
		if sk.Category == "control" && fs.allHeroesControlled() {
			w = 5
		}
		weights[i] = w
		total += w
	}
	r := rand.Intn(total)
	for i, sk := range usable {
		r -= weights[i]
		if r < 0 {
			return sk
		}
	}
	return usable[len(usable)-1]
}
