package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"math/rand"

	// fighttargets.go —— 目标解析器（M5.2，设计 §4.7①"目标选择归调用侧解析成
	// fighter_id"的通用实现）。
	//
	// 镜像基线 stub_login.py 的三件套（语义逐条对齐）：
	//   - _logic_row_col：order -> (row,col)，col=(order-1)%5、row=(order-1)//5
	//     （客户端 get_pixel_pos_by_logic_pos 同款，每行 5 列）；
	//   - _aoe_offsets：around=3x3 去中心八格 / rect=W×H 去中心 / cross=上下左右
	//     四格 / line=直线四格（axis row 只取水平、col 只取竖直——Go 版补齐 axis，
	//     基线 line 未分轴但数据 133040/143020 有 axis）；
	//   - _aoe_pick：中心目标（点选格）活者优先占 1 个名额，点空地取曼哈顿距离
	//     最近的活单位；其余候选按 (距离, order) 排序补足到 count。
	//
	// 其余 selector（Go 版扩展，全部有 skills.json 数据背书）：
	//   - single：点选目标（寻址失败/死亡报错，attackHandler 同口径）；
	//   - all：该阵营全部存活单位（剑指亡魂 敌方 all / 灵公显圣 己方 all）；
	//   - sort：按 by=hp_percent/speed 升降序取前 count 个；敌方 sort 一律强制
	//     include_selected（parseTargetSpec 归一化，块 A 全门派硬规则）：点选
	//     目标占 1 席，其余按 by/order 补 count-1。
	//
	// 过滤口径：untargetable 单位（封印/隐身）不可被选中——除非 spec.allow_sealed
	// （六棱飞霜"被封印目标爆裂"这类要选中封印单位的技能，_why 实证）。
	// revive 类需要选尸体：spec.include_dead=true 时存活过滤改为只取 hp<=0。

	"fmt"
	summonpkg "fs2server/internal/summon"
	"sort"
	"strings"
)

// targetSpec 目标选择声明（skills.json 组级 target / 效果级 target 的 Go 形态）。
type targetSpec struct {
	Side            string // enemy / ally / self（空=跟随组级）
	Selector        string // single / all / area / sort（空=single）
	Shape           string // around / cross / rect / line
	Axis            string // line 的轴向：row（水平）/ col（竖直）
	W, H            int    // rect 尺寸
	Count           int    // area/sort 最大目标数（0=不限）
	CountByGrade    []int  // area/sort 最大目标数随技能等级（睥睨天下 2/3/4/5）
	By              string // sort 排序键：hp_percent / speed
	Order           string // sort 排序方向：asc / desc
	IncludeSelected bool   // sort 时点选目标优先占 1 席（敌方 sort 由 parseTargetSpec 强制 true，块 A 全门派）
	// IncludeSelectedSet 数据是否**显式**声明了 include_selected：显式 false
	// 用于「其余 N 个」语义（神兽 920 地涌金莲「其余3个为血最少的目标」——
	// 点选目标已由前一段命中，排序段必须排除它），不再被块 A 归一化覆盖。
	IncludeSelectedSet bool
	AllowSealed        bool     // 不过滤 untargetable（六棱飞霜爆裂）
	IncludeDead        bool     // 只选尸体（revive 类）
	CondStates         []string // 只选带任一状态的单位（挽歌：中风寒/星落/风魂的）
	ExcludeStates      []string // 排除带任一状态的单位（报恩：对毁劫状态目标无效）
	CondRaces          []string // 只选指定灵兽种族（森罗/高级召梦「魂类灵兽」）
	CondUnitType       string   // 只选指定单位类型（summon=灵兽；残景/逝魂/缚魂/召梦）
	Fanwei             string   // scope=fanweiN：直接引用客户端 range_type 偏移表

	// count_resource（回魂咒 132100）：数量由施法者资源决定——消耗几个灵魂
	// 复活几个，没资源时至少 min 个（基线 engine._resolve_target 同口径）。
	CountResource    string
	CountResMin      int
	CountResMax      int // 0=不限
	CountResourceSet bool

	// Fixed（触发框架 #59）：固定单位寻址——hit/attacked 触发的缺省目标指向
	// 事件相对方（一刀两断打被打者、反震打攻击者），不经 side/selector 几何。
	Fixed    int32
	FixedSet bool

	// Random（睥睨天下 113030）：范围内随机取 count 个，中心保留。
	Random bool

	// CountMin/CountMax（玉虚 153040 听天由命）：selector=random 时目标数量
	// 在 [min,max] 内均匀随机（未声明时回退 Count）。
	CountMin int
	CountMax int

	// ExcludeCenter（六棱飞霜 142030）：area 结果剔除中心——desc「除了选中
	// 爆裂的目标，受到伤害的单位有几率被封印」，封印只落波及者。
	ExcludeCenter bool
	// ExcludeCaster（圣巫 132090 CD 联动）：选本方单位时排除施法者——
	// desc「使本方其余人圣巫技能进入冷却」，施法者自身由 resolveSkill 常规登记。
	ExcludeCaster bool
}

// parseTargetSpec 从 JSON 声明解析（无声明返回 nil——调用侧回退组级或点选）。
func parseTargetSpec(m map[string]any) *targetSpec {
	if m == nil {
		return nil
	}
	s := &targetSpec{}
	get := func(k string) (string, bool) {
		v, ok := m[k]
		if !ok || v == nil {
			return "", false
		}
		str, ok := v.(string)
		return str, ok
	}
	if v, ok := get("side"); ok {
		s.Side = v
	}
	if v, ok := get("selector"); ok {
		s.Selector = v
	}
	if v, ok := get("shape"); ok {
		s.Shape = v
	}
	if v, ok := get("fanwei"); ok {
		s.Fanwei = v
	}
	if v, ok := get("axis"); ok {
		s.Axis = v
	}
	if v, ok := get("by"); ok {
		s.By = v
	}
	if v, ok := get("order"); ok {
		s.Order = v
	}
	if v, ok := m["w"].(float64); ok {
		s.W = int(v)
	}
	if v, ok := m["h"].(float64); ok {
		s.H = int(v)
	}
	if v, ok := m["count"].(float64); ok {
		s.Count = int(v)
	}
	// count_by_grade（睥睨天下 113030：客户端 desc 随机 2/3/4/5 个目标）。
	if arr, ok := m["count_by_grade"].([]any); ok && len(arr) > 0 {
		for _, x := range arr {
			if f, ok2 := x.(float64); ok2 {
				s.CountByGrade = append(s.CountByGrade, int(f))
			}
		}
	}
	if v, ok := m["include_selected"].(bool); ok {
		s.IncludeSelected = v
		s.IncludeSelectedSet = true
	}
	if v, ok := m["allow_sealed"].(bool); ok {
		s.AllowSealed = v
	}
	if v, ok := m["include_dead"].(bool); ok {
		s.IncludeDead = v
	}
	if v, ok := m["random"].(bool); ok {
		s.Random = v
	}
	if v, ok := m["count_min"].(float64); ok {
		s.CountMin = int(v)
	}
	if v, ok := m["count_max"].(float64); ok {
		s.CountMax = int(v)
	}
	if v, ok := m["exclude_center"].(bool); ok {
		s.ExcludeCenter = v
	}
	if v, ok := m["exclude_caster"].(bool); ok {
		s.ExcludeCaster = v
	}
	if raw, ok := m["cond_state"].([]any); ok {
		for _, x := range raw {
			if str, ok := x.(string); ok {
				s.CondStates = append(s.CondStates, str)
			}
		}
	}
	if raw, ok := m["exclude_state"].([]any); ok {
		for _, x := range raw {
			if str, ok := x.(string); ok {
				s.ExcludeStates = append(s.ExcludeStates, str)
			}
		}
	}
	if raw, ok := m["cond_race"].([]any); ok {
		for _, x := range raw {
			if str, ok := x.(string); ok {
				s.CondRaces = append(s.CondRaces, str)
			}
		}
	}
	if str, ok := m["cond_unit_type"].(string); ok {
		s.CondUnitType = str
	}
	if cr, ok := m["count_resource"].(map[string]any); ok {
		s.CountResourceSet = true
		if str, ok := cr["resource"].(string); ok {
			s.CountResource = str
		}
		if v, ok := cr["min"].(float64); ok {
			s.CountResMin = int(v)
		}
		if v, ok := cr["max"].(float64); ok {
			s.CountResMax = int(v)
		}
	}
	// AOE 首选目标硬规则（2026-12-02 西昆仑保真修复块 A，**全门派**）：
	// 敌方 sort 选择器一律"点选目标占 1 席"。客户端玩家点选谁，谁就必须是
	// 首个目标——desc 口径「对点选目标及……」。旧实现只有水明决 132010 配了
	// include_selected，其余敌方 sort 技（风寒 141010 / 星落 141020 / 142080 /
	// 131080 / 161050）的首目标完全由排序键碰运气决定，点选慢速怪时首目标
	// 错位（动画/受击顺序与客户端预期不符）。area 已以点选为中心、all 全选，
	// 无需归一化。side 缺省在 resolveTargets 内等价 enemy，故空 side 同样适用。
	if (s.Side == "enemy" || s.Side == "") && s.Selector == "sort" && s.Count > 0 && !s.IncludeDead && !s.IncludeSelectedSet {
		s.IncludeSelected = true
	}
	return s
}

// flipTargetSpec 敌方施法视角翻转（设计 §4.1）：enemy<->ally，self/触发寻址
// （attacker/master）与 Fixed/FixedSet 保持不变。返回副本，不污染数据源或
// 组级共享指针。
func flipTargetSpec(spec *targetSpec) *targetSpec {
	if spec == nil {
		return nil
	}
	c := *spec
	switch c.Side {
	case "enemy":
		c.Side = "ally"
	case "ally":
		c.Side = "enemy"
	}
	return &c
}

// fightPosColCount 每行 5 列（基线 FIGHT_POS_COL_COUNT，get_pixel_pos_by_logic_pos 同款）。
const fightPosColCount = 5

// fightRowCol order -> (row, col)，均从 0 起（基线 _logic_row_col 同款）。
func fightRowCol(order int32) (int, int) {
	o := int(order) - 1
	return o / fightPosColCount, o % fightPosColCount
}

// fanweiOffsets 客户端 fight/range_type.lua.dec 的权威范围偏移表（除中心外的
// 格子偏移 (dr,dc)=行/列差，逐字转录）。skills_data.json 大量「对敌方/己方
// 范围目标」类技能（15/16 门派 legacy 导出，fanwei1 达 132 条）没有审核
// target 声明，只带 scope=fanweiN——客户端就是拿 scope 查这张表画选目标
// 高亮的，服务端必须按同一张表解析命中集合，否则 AOE 只打点选的 1 个目标。
// teshu1 无 range_type 条目，偏移硬编码在 fight_select_mgr.lua.dec（一线斩：
// 同列 1..5 行）。
var fanweiOffsets = map[string][][2]int{
	"fanwei1":  {{-1, 0}, {0, -1}, {0, 1}, {1, 0}},
	"fanwei2":  {{-1, -1}, {-1, 0}, {-1, 1}, {0, -1}, {0, 1}, {1, -1}, {1, 0}, {1, 1}},
	"fanwei3":  {{-1, -2}, {-1, -1}, {-1, 0}, {-1, 1}, {-1, 2}, {0, -2}, {0, -1}, {0, 1}, {0, 2}, {1, -2}, {1, -1}, {1, 0}, {1, 1}, {1, 2}},
	"fanwei4":  {{0, -2}, {0, -1}, {0, 1}, {0, 2}},
	"fanwei5":  {{-2, 0}, {-1, 0}, {1, 0}, {2, 0}},
	"fanwei6":  {{-1, -1}, {-1, 1}, {0, -2}, {0, 2}},
	"fanwei7":  {{-1, 0}, {0, 1}, {-1, 1}},
	"fanwei8":  {{0, -1}, {0, 1}},
	"fanwei9":  {{2, 0}, {1, 1}, {1, -1}},
	"fanwei10": {{-1, -1}, {1, 1}, {-1, 1}, {1, -1}},
	"fanwei13": {{-1, -1}, {-2, 0}, {-1, 0}, {-1, 1}, {0, -2}, {0, -1}, {0, 1}, {0, 2}, {1, -1}, {1, 0}, {1, 1}, {2, 0}},
	"fanwei14": {{0, -1}, {0, 1}, {1, -1}, {1, 0}, {1, 1}, {2, -1}, {2, 0}, {2, 1}, {3, -1}, {3, 0}, {3, 1}, {4, -1}, {4, 0}, {4, 1}, {5, -1}, {5, 0}, {5, 1}},
	"fanwei15": {{-2, -2}, {-1, -1}, {2, 2}, {1, 1}, {-1, 1}, {-2, 2}, {1, -1}, {2, -2}},
	"teshu1":   {{1, 0}, {2, 0}, {3, 0}, {4, 0}, {5, 0}},
}

// scopeTargetSpec 组级目标声明解析（唯一入口）：审核 target 优先；无审核但
// scope 命中 range_type 表时按「点选中心 + 范围偏移」生成 area 声明，上限 =
// 偏移数 + 1（中心占 1 席，基线 _aoe_pick 口径）。side 按 desc 措辞：
// 「为己方范围目标」（金仙阵 1531302）→ ally，其余（对敌方范围目标）→ enemy。
// 都不命中返回 nil——调用侧维持旧口径（点选单体）。
func scopeTargetSpec(info *skillpkg.SkillData) *targetSpec {
	if info == nil {
		return nil
	}
	if s := parseTargetSpec(info.Target); s != nil {
		return s
	}
	offs, ok := fanweiOffsets[info.Scope]
	if !ok {
		return nil
	}
	side := "enemy"
	if strings.Contains(info.Desc, "己方") {
		side = "ally"
	}
	return &targetSpec{Side: side, Selector: "area", Fanwei: info.Scope, Count: len(offs) + 1}
}

// aoeOffsets 除中心外的格子偏移集合（基线 _aoe_offsets 同款 + line 分轴）。
// Fanwei 声明优先（客户端 range_type 权威表，覆盖 cross/rect 表达不了的
// 不规则形状 fanwei7/fanwei9/fanwei10/teshu1）。
func aoeOffsets(spec *targetSpec) map[[2]int]bool {
	if offs, ok := fanweiOffsets[spec.Fanwei]; ok {
		out := make(map[[2]int]bool, len(offs))
		for _, o := range offs {
			out[o] = true
		}
		return out
	}
	shape := spec.Shape
	w, h := spec.W, spec.H
	if w <= 0 {
		w = 3
	}
	if h <= 0 {
		h = 3
	}
	out := map[[2]int]bool{}
	switch shape {
	case "rect":
		hw, hh := w/2, h/2
		for dr := -hh; dr <= hh; dr++ {
			for dc := -hw; dc <= hw; dc++ {
				if dr != 0 || dc != 0 {
					out[[2]int{dr, dc}] = true
				}
			}
		}
	case "cross":
		out[[2]int{0, -1}] = true
		out[[2]int{0, 1}] = true
		out[[2]int{-1, 0}] = true
		out[[2]int{1, 0}] = true
	case "line":
		// 直线：axis=row 水平贯穿（左右），axis=col 竖直贯穿（上下）；
		// 未声明 axis 时四向都取（基线 line 同款粗口径）。
		if spec.Axis != "col" {
			out[[2]int{0, -1}] = true
			out[[2]int{0, 1}] = true
		}
		if spec.Axis != "row" {
			out[[2]int{-1, 0}] = true
			out[[2]int{1, 0}] = true
		}
	default: // around：3x3 去中心（fanwei2 八格）
		for dr := -1; dr <= 1; dr++ {
			for dc := -1; dc <= 1; dc++ {
				if dr != 0 || dc != 0 {
					out[[2]int{dr, dc}] = true
				}
			}
		}
	}
	return out
}

// resolveTargets 把目标声明解析成 fighter_id 列表（顺序即行产出顺序）。
// caster 施法者；cmdForce/cmdOrder 是客户端点选的逻辑位（325 包），area/sort
// 的"点选目标"按它找。解析不出目标返回空列表（调用侧决定报错或静默跳过——
// revive 无尸体、dispel 无状态这类属合法空）。
func resolveTargets(ctx *TurnCtx, spec *targetSpec, caster, cmdForce, cmdOrder int32) []int32 {
	if spec == nil {
		spec = &targetSpec{Side: "enemy", Selector: "single"}
	}
	// 固定单位寻址（触发框架 #59）：登记即可寻址，不做存活过滤——死亡事件
	// 的缺省目标（自身）与 revive 原语（只对尸体生效）都要寻址到阵亡单位；
	// 存活约束由各效果自行判定（applyDamage/applyRevive 各有闸）。
	if spec.FixedSet {
		if _, _, ok := ctx.HPInfoOf(spec.Fixed); ok {
			return []int32{spec.Fixed}
		}
		return nil
	}
	// count_resource 展开（回魂咒）：n = max(min, 持有量)，cap 钳制；无资源
	// 时至少 min（基线 engine._resolve_target）。
	if spec.CountResourceSet && spec.CountResource != "" {
		n := int(ctx.ResourceOf(caster, spec.CountResource))
		if n < spec.CountResMin {
			n = spec.CountResMin
		}
		if spec.CountResMax > 0 && n > spec.CountResMax {
			n = spec.CountResMax
		}
		if n > spec.Count {
			spec.Count = n
		}
	}
	side := spec.Side
	if side == "" {
		side = "enemy"
	}
	selector := spec.Selector
	if selector == "" {
		selector = "single"
	}
	alive := func(id int32) bool {
		hp, _, ok := ctx.HPInfoOf(id)
		return ok && hp > 0
	}
	// 保护单位（杀劫副本「殿下」）：只有按格子结算的范围技（area）能波及，
	// 单体 / 全体 / 随机 / 排序一律不可选中（设计方案 §9 A6；用户 2026-12-05
	// 拍板「玩家 AOE 可波及」）。
	allowProtected := selector == "area"
	eligible := func(id int32) bool {
		if spec.IncludeDead {
			return !alive(id) // 只选尸体
		}
		if !alive(id) {
			return false
		}
		if !allowProtected {
			if ut, ok := ctx.UnitOf(id); ok && ut == UnitProtected {
				return false
			}
		}
		// CD 联动（132090）：本方其余人——施法者自身由常规 CD 登记覆盖。
		if spec.ExcludeCaster && id == caster {
			return false
		}
		// untargetable 过滤只对**敌方侧**生效（封印/隐身不可被攻击选中）。
		// 己方侧不过滤（2026-12-02 修复，录像 18-59-07 回合 4 实证）：雪衣给
		// 带镜天（封印）的己方上隐身、镜天给已被封印的己方补封——都被旧过滤
		// 拦成 0 目标（13 施法包正常、扣蓝正常、状态行消失）。己方增益技
		// 目标封印单位属合法操作，过滤会导致说明与生效脱节。
		if spec.Side == "enemy" && !spec.AllowSealed && ctx.HasFlag(id, FlagUntargetable) {
			return false
		}
		// 单位类型限定（残景/逝魂/缚魂/召梦/灵魂隔断：目标必须是灵兽）。
		if spec.CondUnitType != "" {
			ut, ok := ctx.UnitOf(id)
			if !ok {
				return false
			}
			switch spec.CondUnitType {
			case "summon":
				if ut != UnitSummon {
					return false
				}
			case "hero":
				if ut != UnitHero {
					return false
				}
			case "enemy":
				if ut != UnitEnemy {
					return false
				}
			}
		}
		// 排除状态（报恩「对毁劫状态的目标无效」）。
		for _, k := range spec.ExcludeStates {
			if ctx.HasState(id, k) {
				return false
			}
		}
		// 灵兽种族限定（森罗/高级召梦「魂类灵兽」）：summonpkg.SummonProp.Race。
		if len(spec.CondRaces) > 0 {
			r := unitRaceOf(ctx, id)
			hit := false
			for _, want := range spec.CondRaces {
				if r == want {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		if len(spec.CondStates) > 0 {
			for _, k := range spec.CondStates {
				if ctx.HasState(id, k) {
					return true
				}
			}
			return false
		}
		return true
	}
	// 阵营成员（我方=force1 的玩家+灵兽；敌方=force2 的怪）
	membersOf := func(side string) []int32 {
		var out []int32
		want := int32(1)
		if side == "enemy" {
			want = 2
		}
		for id, p := range ctx.positions {
			if p.force == want && eligible(id) {
				out = append(out, id)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}

	switch side {
	case "self":
		return []int32{caster}
	case "ally", "enemy":
	default:
		return nil
	}

	switch selector {
	case "single":
		id, ok := ctx.FighterAt(cmdForce, cmdOrder)
		if ok && eligible(id) {
			// 点选位必须真的属于目标阵营：己方单体（自动法宝回血等）被传了
			// 敌方点选位时不能把敌人当治疗目标（录像 100008-2026-12-16-17-26-46
			// 四海升平给敌方 +204 气血）。
			for _, m := range membersOf(side) {
				if m == id {
					return []int32{id}
				}
			}
		}
		if side == "ally" && !spec.IncludeDead {
			// 己方单体兜底：气血百分比最低的合格己方单位。
			members := membersOf(side)
			sort.SliceStable(members, func(i, j int) bool {
				hi, mi, oki := ctx.HPInfoOf(members[i])
				hj, mj, okj := ctx.HPInfoOf(members[j])
				if oki && okj && mi > 0 && mj > 0 {
					li, lj := int64(hi)*int64(mj), int64(hj)*int64(mi)
					if li != lj {
						return li < lj
					}
				}
				return ctx.positions[members[i]].order < ctx.positions[members[j]].order
			})
			if len(members) > 0 {
				return members[:1]
			}
			return nil
		}
		// 点选位无合格单位：点选目标死了/被封印——敌人侧按基线 _aoe_pick
		// 口径取曼哈顿最近活单位兜底（只对敌方可选目标做，己方/尸体不兜底）
		if side == "enemy" && !spec.IncludeDead && !spec.AllowSealed {
			if near := nearestEligible(ctx, membersOf(side), cmdForce, cmdOrder); near != 0 {
				return []int32{near}
			}
		}
		return nil

	case "all":
		// 该阵营全部**合格**单位（剑指亡魂 敌方 all / 灵公显圣 己方 all）：
		// 尸体/封印（untargetable）不算——与基线 _pick 口径一致，不可选目标
		// 不进目标列表。
		var out []int32
		for _, id := range membersOf(side) {
			if eligible(id) {
				out = append(out, id)
			}
		}
		return out

	case "area":
		// 中心 = **客户端点选坐标**（不是"最近的活单位"）。
		// 用户口径 2026-12-03：固定形状 AOE（十字/3×3/3×5/直线）在点选
		// **已死亡单位或空白格**时，必须按该坐标释放并判定范围内活敌；
		// 旧实现用 nearestEligible 把中心挪到最近活单位 → 命中集合整体错位
		// （真机十字斩点死怪命中错误）。
		centerID, hasCenter := ctx.FighterAt(cmdForce, cmdOrder)
		baseOrder := cmdOrder
		if hasCenter {
			baseOrder = ctx.positions[centerID].order
		}
		if baseOrder <= 0 {
			// 无点选位（触发/脚本路径）：兜底最近合格单位作中心。
			near := nearestEligible(ctx, membersOf(side), cmdForce, cmdOrder)
			if near == 0 {
				return nil
			}
			baseOrder = ctx.positions[near].order
			centerID, hasCenter = near, true
		}
		cr, cc := fightRowCol(baseOrder)
		out := []int32{}
		// 中心格有合格单位时排首（点选目标优先，客户端受击顺序）。
		if hasCenter && eligible(centerID) {
			out = append(out, centerID)
		}
		if spec.Count > 0 && len(out) >= spec.Count {
			return out
		}
		// 范围内其余候选：按 (曼哈顿距离, order) 升序补足
		type cand struct {
			dist, order, id int32
		}
		offs := aoeOffsets(spec)
		cands := []cand{}
		for _, id := range membersOf(side) {
			if hasCenter && id == centerID {
				continue
			}
			r, c := fightRowCol(ctx.positions[id].order)
			dr, dc := r-cr, c-cc
			if offs[[2]int{dr, dc}] {
				cands = append(cands, cand{dist: int32(abs(dr) + abs(dc)), order: ctx.positions[id].order, id: id})
			}
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].dist != cands[j].dist {
				return cands[i].dist < cands[j].dist
			}
			return cands[i].order < cands[j].order
		})
		for _, c := range cands {
			if spec.Count > 0 && len(out) >= spec.Count {
				break
			}
			out = append(out, c.id)
		}
		// 随机口径（睥睨天下 113030，基线 stub_login.py:5719-5731）：中心保留，
		// 其余从范围内候选随机取 count-1——非随机会恒定打同一批目标。
		if spec.Random && spec.Count > 1 && len(out) > spec.Count {
			rand.Shuffle(len(out)-1, func(i, j int) {
				out[i+1], out[j+1] = out[j+1], out[i+1]
			})
			out = out[:spec.Count]
		}
		if spec.ExcludeCenter && hasCenter && len(out) > 0 && out[0] == centerID {
			out = out[1:]
		}
		return out

	case "random":
		// 纯随机选取（触发框架 #64：失心/遗言/魔将/血咒/天威/追杀等「随机
		// 1 个敌方」口径）——洗牌取 count（缺省 1）。count_min/count_max 声明时
		// 数量在区间内均匀随机（玉虚 153040「随机 2~10 个目标」）。
		members := membersOf(side)
		rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
		n := spec.Count
		if spec.CountMax > 0 {
			lo, hi := spec.CountMin, spec.CountMax
			if lo < 1 {
				lo = 1
			}
			if hi < lo {
				hi = lo
			}
			n = lo + rand.Intn(hi-lo+1)
		}
		if n <= 0 {
			n = 1
		}
		if n > len(members) {
			n = len(members)
		}
		return members[:n]

	case "sort":
		members := membersOf(side)
		// 形状约束（露华引 132050：desc「为己方3*3范围内的4个血量最低的单位」）：
		// sort 缺省取全阵营排序；声明 shape/fanwei 时先圈定范围——中心 = 点选位
		// 合格单位，否则 nearestEligible 兜底（与 area 分支同口径），候选收敛为
		// 中心 + aoeOffsets(spec) 覆盖格内的成员，再走下方排序/占席。无 shape
		// 的 sort 技能（水明决 132010 / 传染 131080 / 风寒 141010 等）不受影响。
		if spec.Shape != "" || spec.Fanwei != "" {
			// 与 area 分支同口径（用户口径 2026-12-03）：中心用**点选坐标**，
			// 点选已死亡/空白格时按该坐标圈范围，不把中心挪到最近活单位。
			centerID, hasCenter := ctx.FighterAt(cmdForce, cmdOrder)
			baseOrder := cmdOrder
			if hasCenter {
				baseOrder = ctx.positions[centerID].order
			}
			if baseOrder <= 0 {
				near := nearestEligible(ctx, members, cmdForce, cmdOrder)
				if near == 0 {
					return nil
				}
				baseOrder = ctx.positions[near].order
				centerID, hasCenter = near, true
			}
			offs := aoeOffsets(spec)
			cr, cc := fightRowCol(baseOrder)
			inRange := map[int32]bool{}
			if hasCenter && eligible(centerID) {
				inRange[centerID] = true
			}
			for _, id := range members {
				if hasCenter && id == centerID {
					continue
				}
				r, c := fightRowCol(ctx.positions[id].order)
				if offs[[2]int{r - cr, c - cc}] {
					inRange[id] = true
				}
			}
			filtered := make([]int32, 0, len(inRange))
			for _, id := range members {
				if inRange[id] {
					filtered = append(filtered, id)
				}
			}
			members = filtered
		}
		// 点选目标优先占席（块 A 硬规则；水明决 132010 的 include_selected 是
		// 同一口径的显式声明）。只认"点选位确有本阵营合格单位"的情形——玩家
		// 误点己方单位时不能把己方单位塞进敌方目标列表（旧实现无条件插入）。
		var selected int32
		if spec.IncludeSelected && side != "self" {
			if id, ok := ctx.FighterAt(cmdForce, cmdOrder); ok && eligible(id) {
				for _, m := range members {
					if m == id {
						selected = id
						break
					}
				}
			}
		}
		others := make([]int32, 0, len(members))
		for _, id := range members {
			if id != selected {
				others = append(others, id)
			}
		}
		sorted := others
		if spec.By != "" && len(others) > 0 {
			type kv struct {
				id  int32
				key int64
				ord int32
			}
			kvs := make([]kv, 0, len(others))
			for _, id := range others {
				p := ctx.positions[id]
				var key int64
				switch spec.By {
				case "hp_percent":
					hp, maxHP, ok := ctx.HPInfoOf(id)
					if !ok || maxHP <= 0 {
						key = 0
					} else {
						key = int64(hp) * 1000 / int64(maxHP) // ×1000 保排序精度
					}
				case "speed":
					v, ok := ctx.AttrOf(id, "iSpeed")
					if !ok {
						key = 0
					} else {
						key = int64(v)
					}
				default:
					// 通用属性键排序（魔将 1975「攻击最高的单位」= by=iAttack）：
					// 数据声明任意属性键即可，不写技能分支；空 by 保持站位顺序。
					if spec.By != "" {
						if v, ok := ctx.AttrOf(id, spec.By); ok {
							key = int64(v)
						}
					} else {
						key = int64(p.order)
					}
				}
				kvs = append(kvs, kv{id: id, key: key, ord: p.order})
			}
			desc := spec.Order == "desc"
			sort.Slice(kvs, func(i, j int) bool {
				if kvs[i].key != kvs[j].key {
					if desc {
						return kvs[i].key > kvs[j].key
					}
					return kvs[i].key < kvs[j].key
				}
				return kvs[i].ord < kvs[j].ord
			})
			sorted = make([]int32, 0, len(kvs))
			for _, x := range kvs {
				sorted = append(sorted, x.id)
			}
		}
		// 组装：点选目标占 1 席，其余按 by/order 补 Count-1（块 A）。无点选
		// 目标时维持旧口径（排序结果前 Count 个）。
		if selected != 0 {
			if spec.Count == 1 {
				return []int32{selected}
			}
			if spec.Count > 1 && len(sorted) > spec.Count-1 {
				sorted = sorted[:spec.Count-1]
			}
			return append([]int32{selected}, sorted...)
		}
		if spec.Count > 0 && len(sorted) > spec.Count {
			sorted = sorted[:spec.Count]
		}
		return sorted
	}
	return nil
}

// nearestEligible 曼哈顿距离最近的合格单位（点空地/中心已死的兜底，
// 基线 _aoe_pick 同款；并列取 fighter_id 小者）。
func nearestEligible(ctx *TurnCtx, cands []int32, force, order int32) int32 {
	if len(cands) == 0 {
		return 0
	}
	// 点击位也换算成 row/col（点空地时点击位上不一定有单位）
	clickRow, clickCol := fightRowCol(order)
	_ = force // 力场不参与距离（网格对全阵统一）
	best, bestD := int32(0), int64(1<<62)
	for _, id := range cands {
		p, ok := ctx.positions[id]
		if !ok {
			continue
		}
		r, c := fightRowCol(p.order)
		d := abs(int(r-clickRow)) + abs(int(c-clickCol))
		if int64(d) < bestD || (int64(d) == bestD && id < best) {
			best, bestD = id, int64(d)
		}
	}
	return best
}

// unitRaceOf 单位灵兽种族（summon 实例 TypeID → info_summon_prop.race；
// 英雄/怪返回空串）。种族名与客户端一致：仙灵/精怪/魔/魂/异物。
func unitRaceOf(ctx *TurnCtx, id int32) string {
	if ctx == nil || ctx.src == nil {
		return ""
	}
	bs, ok := ctx.src.(*BattleState)
	if !ok {
		return ""
	}
	if s := bs.summonByID(id); s != nil {
		return summonpkg.SummonProp(s.TypeID).Race
	}
	return ""
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// targetSpecString 调试/错误信息用。
func (s *targetSpec) String() string {
	if s == nil {
		return "<nil>"
	}
	return fmt.Sprintf("{side:%s sel:%s shape:%s count:%d}", s.Side, s.Selector, s.Shape, s.Count)
}
