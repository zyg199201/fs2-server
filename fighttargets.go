package fs2server

import "math/rand"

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
//   - sort：按 by=hp_percent/speed 升降序取前 count 个；include_selected=true
//     时点选目标优先占 1 席（水明决 _why「点选对象+血量百分比最少的3个」）。
//
// 过滤口径：untargetable 单位（封印/隐身）不可被选中——除非 spec.allow_sealed
// （六棱飞霜"被封印目标爆裂"这类要选中封印单位的技能，_why 实证）。
// revive 类需要选尸体：spec.include_dead=true 时存活过滤改为只取 hp<=0。

import (
	"fmt"
	"sort"
)

// targetSpec 目标选择声明（skills.json 组级 target / 效果级 target 的 Go 形态）。
type targetSpec struct {
	Side            string   // enemy / ally / self（空=跟随组级）
	Selector        string   // single / all / area / sort（空=single）
	Shape           string   // around / cross / rect / line
	Axis            string   // line 的轴向：row（水平）/ col（竖直）
	W, H            int      // rect 尺寸
	Count           int      // area/sort 最大目标数（0=不限）
	By              string   // sort 排序键：hp_percent / speed
	Order           string   // sort 排序方向：asc / desc
	IncludeSelected bool     // sort 时点选目标优先占 1 席（水明决）
	AllowSealed     bool     // 不过滤 untargetable（六棱飞霜爆裂）
	IncludeDead     bool     // 只选尸体（revive 类）
	CondStates      []string // 只选带任一状态的单位（挽歌：中风寒/星落/风魂的）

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

	// ExcludeCenter（六棱飞霜 142030）：area 结果剔除中心——desc「除了选中
	// 爆裂的目标，受到伤害的单位有几率被封印」，封印只落波及者。
	ExcludeCenter bool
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
	if v, ok := m["include_selected"].(bool); ok {
		s.IncludeSelected = v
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
	if v, ok := m["exclude_center"].(bool); ok {
		s.ExcludeCenter = v
	}
	if raw, ok := m["cond_state"].([]any); ok {
		for _, x := range raw {
			if str, ok := x.(string); ok {
				s.CondStates = append(s.CondStates, str)
			}
		}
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
	return s
}

// fightPosColCount 每行 5 列（基线 FIGHT_POS_COL_COUNT，get_pixel_pos_by_logic_pos 同款）。
const fightPosColCount = 5

// fightRowCol order -> (row, col)，均从 0 起（基线 _logic_row_col 同款）。
func fightRowCol(order int32) (int, int) {
	o := int(order) - 1
	return o / fightPosColCount, o % fightPosColCount
}

// aoeOffsets 除中心外的格子偏移集合（基线 _aoe_offsets 同款 + line 分轴）。
func aoeOffsets(spec *targetSpec) map[[2]int]bool {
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
	eligible := func(id int32) bool {
		if spec.IncludeDead {
			return !alive(id) // 只选尸体
		}
		if !alive(id) {
			return false
		}
		if !spec.AllowSealed && ctx.HasFlag(id, FlagUntargetable) {
			return false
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
		if !ok || !eligible(id) {
			// 点选位无合格单位：点选目标死了/被封印——敌人侧按基线 _aoe_pick
			// 口径取曼哈顿最近活单位兜底（只对敌方可选目标做，己方/尸体不兜底）
			if side == "enemy" && !spec.IncludeDead && !spec.AllowSealed {
				if near := nearestEligible(ctx, membersOf(side), cmdForce, cmdOrder); near != 0 {
					return []int32{near}
				}
			}
			return nil
		}
		return []int32{id}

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
		out := []int32{}
		center, ok := ctx.FighterAt(cmdForce, cmdOrder)
		if !ok || !eligible(center) {
			// 点空地/中心已死：取最近的合格单位当中心（基线 _aoe_pick 口径）；
			// 没有任何合格单位则空手而归
			center = nearestEligible(ctx, membersOf(side), cmdForce, cmdOrder)
			if center == 0 {
				return nil
			}
		}
		out = append(out, center)
		if spec.Count > 0 && len(out) >= spec.Count {
			return out
		}
		// 范围内其余候选：按 (曼哈顿距离, order) 升序补足
		cr, cc := fightRowCol(ctx.positions[center].order)
		type cand struct {
			dist, order, id int32
		}
		cands := []cand{}
		for _, id := range membersOf(side) {
			if id == center {
				continue
			}
			r, c := fightRowCol(ctx.positions[id].order)
			dr, dc := r-cr, c-cc
			if aoeOffsets(spec)[[2]int{dr, dc}] {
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
		if spec.ExcludeCenter && len(out) > 0 && out[0] == center {
			out = out[1:]
		}
		return out

	case "random":
		// 纯随机选取（触发框架 #64：失心/遗言/魔将/血咒/天威/追杀等「随机
		// 1 个敌方」口径）——洗牌取 count（缺省 1）。
		members := membersOf(side)
		rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
		n := spec.Count
		if n <= 0 {
			n = 1
		}
		if n > len(members) {
			n = len(members)
		}
		return members[:n]

	case "sort":
		members := membersOf(side)
		// 合格过滤（尸体/封印不可选——回魂咒 sort 选尸走 IncludeDead 口径）
		filtered := make([]int32, 0, len(members))
		for _, id := range members {
			if eligible(id) {
				filtered = append(filtered, id)
			}
		}
		members = filtered
		// 点选目标优先占席（水明决 _why 口径）
		if spec.IncludeSelected {
			if id, ok := ctx.FighterAt(cmdForce, cmdOrder); ok && eligible(id) && side != "self" {
				found := false
				for _, m := range members {
					if m == id {
						found = true
						break
					}
				}
				if !found {
					members = append([]int32{id}, members...)
				} else {
					// 已在集合里：挪到队首保证"点选对象第一"
					rest := []int32{}
					for _, m := range members {
						if m != id {
							rest = append(rest, m)
						}
					}
					members = append([]int32{id}, rest...)
				}
			}
		}
		if spec.By == "" || len(members) == 0 {
			if spec.Count > 0 && len(members) > spec.Count {
				return members[:spec.Count]
			}
			return members
		}
		type kv struct {
			id  int32
			key int64
			ord int32
		}
		kvs := make([]kv, 0, len(members))
		for _, id := range members {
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
				key = int64(p.order)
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
		out := make([]int32, 0, len(kvs))
		for _, x := range kvs {
			out = append(out, x.id)
		}
		if spec.Count > 0 && len(out) > spec.Count {
			out = out[:spec.Count]
		}
		return out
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
