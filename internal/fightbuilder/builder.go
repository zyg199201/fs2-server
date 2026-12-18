// Package fightbuilder 移植 Python tools/wire_builder.py：
// 把一次施法的全部结果组装成客户端能完整播放的命令组。
//
// 规则（对齐 Python 源码注释）：
//
//	W1 没有 cast() 不能 build()（缺 13 时特效整个不出现）
//	W2 die(t) 必须与对 t 的负伤害同组
//	W3 damage(t) 自动把 t 放进 3 受击
//	W4 heal/mana 必须配百分比
//	W5 同一实例内重复挂同一状态 -> 报错（会重置 bout）
//	W6 20 只在最末出现一次
//	W7 一个 builder 只代表一次施法
package fightbuilder

import "fmt"

const (
	hpProp = "iHpPercent"
	mpProp = "iMpPercent"
)

// WireError 组包时违反客户端契约。
type WireError struct{ Msg string }

func (e *WireError) Error() string { return e.Msg }

func errf(format string, args ...interface{}) error {
	return &WireError{Msg: fmt.Sprintf(format, args...)}
}

// Cmd 是一条命令（[]interface{}，元素为 int/int32/string）。
type Cmd []interface{}

type damageRow struct {
	Cmd    int
	target int32
	value  int32
	crit   bool
}

// tipRow 一条 76「同袍」浮字行：位置是格子坐标（客户端 get_pixel_pos_by_logic_pos），
// 不是单位 id。客户端解析见 fight_protocol.lua.dec:482。
type tipRow struct {
	force int32
	order int32
	value int32
	kind  string
}

type group struct {
	hits      []int32
	damages   []damageRow
	percents  [][3]interface{} // target, prop, value
	addons    []Cmd
	tips      []tipRow     // 76 同袍蓝字浮字（罩子吸收量）
	shapes    [][2]int32   // 80 变身：target, res_id
	fighters  []FighterRow // 40 即时添加战士
	dies      []int32
	quits     []int32
	escapes   []int32
	addonKeys map[[2]interface{}]bool
	heals     []int32
	manas     []int32
}

// FighterRow 一条 40「即时添加战士」行（战斗内新单位入场，死亡分裂用）。
// 客户端消费点：fight_protocol.lua.dec「即时添加战士」→ cur_action.add_fighter_list。
// 含中文名，整条组流须以 UTF-8 下发。
type FighterRow struct {
	FighterID int32
	Name      string
	Force     int32 // 2=敌方（62 添加战士同口径）
	Order     int32 // 站位号（=速度排序键，enemyAttrs 口径）
	ShapeID   int32
	NameColor string // 可空
}

func newGroup() *group {
	return &group{addonKeys: map[[2]interface{}]bool{}}
}

func (g *group) empty() bool {
	return len(g.damages) == 0 && len(g.percents) == 0 && len(g.addons) == 0 &&
		len(g.tips) == 0 && len(g.shapes) == 0 && len(g.fighters) == 0 && len(g.dies) == 0 &&
		len(g.quits) == 0 && len(g.escapes) == 0
}

// WireBuilder 一次施法的命令组装器。
type WireBuilder struct {
	casterID int32
	skillID  string
	groups   []*group
	cast     bool
	noCast   bool // tick 壳模式：Build 省略 11/12/13（DOT 回合结算，见 MarkNoCast）
	pos      [2]int32
	// keepBody 死亡但必须留在战场上的单位（我方英雄/灵兽）：只发 50,die，
	// 不发 82 死亡离场。客户端 do_skill.lua.dec 里 die 的倒地动画 on_finish
	// 条件是 `die and not quit` 才 add_die_addon 立碑留尸；一旦同组有 82，
	// 倒地结束不挂 die 状态，还额外跑 action_quit_fight 把单位从战场摘掉，
	// 于是「尸体都没了」、复活技选不到目标（2026-12-14 真机）。
	keepBody map[int32]bool
	built    bool
}

// NewWireBuilder 创建组装器；posOf 由调用方在 Cast 时给落点。
func NewWireBuilder(casterID int32, skillID string) *WireBuilder {
	return &WireBuilder{
		casterID: casterID, skillID: skillID,
		groups: []*group{newGroup()},
	}
}

// MarkNoCast 标记无施法动作的 tick 壳（DOT 回合结算用，T4.6）：Build 时省略
// 11/12/13——基线 _xk_tick 明确注释"DOT 掉血没有施法动作（不发 13）"，每回合
// 重播施法动画属多余演出。W1 的"缺 13 特效不出现"只约束技能施法；tick 本就
// 不需要特效，受击/掉血/状态行照常消费（基线契约 P7 测试锁定的组形状）。
func (b *WireBuilder) MarkNoCast() {
	if b.cast {
		panic("MarkNoCast 与 Cast 只能二选一")
	}
	b.cast = true
	b.noCast = true
}

// Cast 写 11 攻击者列表与 12 受击位置，并定 13 的落点。
func (b *WireBuilder) Cast(targets []int32, force, order int32) error {
	if b.cast {
		return errf("cast() 只能调用一次（一个 builder = 一次施法）")
	}
	if len(targets) == 0 {
		return errf("cast() 需要至少一个目标")
	}
	b.pos = [2]int32{force, order}
	b.cast = true
	return nil
}

// BeginGroup 显式开始新动作组（连击每段一次施法动画时用）。
func (b *WireBuilder) BeginGroup() {
	if !b.groups[len(b.groups)-1].empty() {
		b.groups = append(b.groups, newGroup())
	}
}

// Damage 写 4 加血（负数=伤害）/5 加法。
func (b *WireBuilder) Damage(target, value int32, kind string, crit bool, hit bool) {
	cmdID := 4
	if kind == "mp" {
		cmdID = 5
	}
	g := b.groups[len(b.groups)-1]
	g.damages = append(g.damages, damageRow{Cmd: cmdID, target: target, value: value, crit: crit})
	// W3：只有真受击的目标进 3；治疗/回蓝不进
	if hit && !containsI32(g.hits, target) {
		g.hits = append(g.hits, target)
	}
}

// Heal 写治疗（正数）并自动带 iHpPercent。
func (b *WireBuilder) Heal(target, value int32, pct *int32) {
	b.Damage(target, abs32(value), "hp", false, false)
	if pct != nil {
		b.Percent(target, hpProp, *pct)
	} else {
		b.groups[len(b.groups)-1].heals = append(b.groups[len(b.groups)-1].heals, target)
	}
}

// Mana 写法力变动并自动带 iMpPercent。
func (b *WireBuilder) Mana(target, value int32, pct *int32) {
	b.Damage(target, value, "mp", false, false)
	if pct != nil {
		b.Percent(target, mpProp, *pct)
	} else {
		b.groups[len(b.groups)-1].manas = append(b.groups[len(b.groups)-1].manas, target)
	}
}

// Percent 写 15 属性（必须在 1..2 内）。
func (b *WireBuilder) Percent(target int32, prop string, value int32) {
	b.groups[len(b.groups)-1].percents = append(b.groups[len(b.groups)-1].percents,
		[3]interface{}{target, prop, value})
}

// Addon 挂状态（50 + 可选 52）。同一动作组内重复挂同一 key 报错（W5）。
func (b *WireBuilder) Addon(target int32, key string, bout *int32, params []int32) error {
	g := b.groups[len(b.groups)-1]
	marker := [2]interface{}{target, key}
	if g.addonKeys[marker] {
		return errf("同一动作组内重复挂 %s 到 %d：会重置 bout，状态清不掉", key, target)
	}
	g.addonKeys[marker] = true
	c := Cmd{50, target, key}
	if bout != nil {
		c = append(c, *bout)
	}
	g.addons = append(g.addons, c)
	if len(params) > 0 {
		c2 := Cmd{52, target, key}
		for _, p := range params {
			c2 = append(c2, p)
		}
		g.addons = append(g.addons, c2)
	}
	return nil
}

// AddonParams 只写 52 状态属性行（param_list 填充客户端 desc_ex 占位符，
// 如蚩尤之力「星图效果：免伤上限增加%s」）。与 Addon 分离：状态 50 行由
// applyState 先发，调用侧追加本行时不能重复挂状态（Addon 的重复检查会拦）。
// 客户端解析（fight_protocol.lua.dec「状态属性」）：msg[4..] 为 param_list。
func (b *WireBuilder) AddonParams(target int32, key string, params []int32) {
	if len(params) == 0 {
		return
	}
	c := Cmd{52, target, key}
	for _, p := range params {
		c = append(c, p)
	}
	b.groups[len(b.groups)-1].addons = append(b.groups[len(b.groups)-1].addons, c)
}

// ClearAddon 写 51 清除状态。
func (b *WireBuilder) ClearAddon(target int32, key string) {
	b.groups[len(b.groups)-1].addons = append(b.groups[len(b.groups)-1].addons, Cmd{51, target, key})
}

// FloatTip 写 76「同袍」蓝字浮字（罩子吸收量）。
// 客户端消费点：fight_protocol.lua.dec:482「同袍」→ cur_action.float_tip_list
// → do_skill_func.lua.dec:4570 用 get_pixel_pos_by_logic_pos(force, order) 定位，
// 所以 force/order 必须是格子坐标且 force ∈ {1,2}（客户端 pos_rule 只认这两套）。
// kind 留空 → 客户端拼「加法」→ 蓝字、no_symbol（不带 "+"）。
func (b *WireBuilder) FloatTip(force, order, value int32, kind string) {
	if force != 1 && force != 2 {
		return // 越界坐标客户端 get_pixel_pos_by_logic_pos 取到 nil，静默不画
	}
	g := b.groups[len(b.groups)-1]
	g.tips = append(g.tips, tipRow{force: force, order: order, value: value, kind: kind})
}

// ChangeShape 写 80 变身（战斗内换外形）。客户端消费点：
// fight_protocol.lua.dec「变身」→ change_shape_list{target_id,res_id}
// → do_skill.lua.dec:701 target.set_resid(res_id)。必须在 1..2 内。
func (b *WireBuilder) ChangeShape(target, resID int32) {
	b.groups[len(b.groups)-1].shapes = append(b.groups[len(b.groups)-1].shapes, [2]int32{target, resID})
}

// AddFighter 写 40 即时添加战士（战斗内新单位入场）。客户端消费点：
// fight_protocol.lua.dec「即时添加战士」→ cur_action.add_fighter_list。
// 含中文名，整条组流须以 UTF-8 下发（BuildFightMsg 的 utf8 由调用方选择）。
func (b *WireBuilder) AddFighter(row FighterRow) {
	b.groups[len(b.groups)-1].fighters = append(b.groups[len(b.groups)-1].fighters, row)
}

// Die 标记目标死亡（W2：必须有同组负伤害）。
func (b *WireBuilder) Die(target int32) error {
	var g *group
	for _, grp := range b.groups {
		if hasNegativeDamage(grp, target) && hasHPZero(grp, target) {
			g = grp
			break
		}
	}
	if g == nil {
		for _, grp := range b.groups {
			if hasNegativeDamage(grp, target) {
				g = grp
				break
			}
		}
	}
	if g == nil {
		return errf("die(%d) 前面没有对它的负伤害：客户端不会播倒地动画", target)
	}
	if !containsI32(g.dies, target) {
		g.dies = append(g.dies, target)
	}
	if !containsI32(g.hits, target) {
		g.hits = append(g.hits, target)
	}
	return nil
}

// KeepBody 声明该目标死亡后尸体留在战场（我方英雄/灵兽）：Build 只发 50,die，
// 不发 82 死亡离场。必须在 Die 之前或之后均可调用（Build 时统一按集合判定）。
func (b *WireBuilder) KeepBody(target int32) {
	if b.keepBody == nil {
		b.keepBody = map[int32]bool{}
	}
	b.keepBody[target] = true
}

// Quit / Escape 写 82 死亡离场 / 83 逃跑。
func (b *WireBuilder) Quit(target int32) {
	b.groups[len(b.groups)-1].quits = append(b.groups[len(b.groups)-1].quits, target)
}
func (b *WireBuilder) Escape(target int32) {
	b.groups[len(b.groups)-1].escapes = append(b.groups[len(b.groups)-1].escapes, target)
}

// Build 产出命令流 [][]interface{}；boutEnd 控制是否追加 20。
func (b *WireBuilder) Build(boutEnd bool) ([]Cmd, error) {
	if !b.cast {
		return nil, errf("没有 cast()：缺 13 放法，客户端不会画任何特效")
	}
	if b.built {
		return nil, errf("build() 只能调用一次；第二次施法请新建 builder")
	}
	for i, g := range b.groups {
		hpSeen, mpSeen := map[int32]bool{}, map[int32]bool{}
		for _, p := range g.percents {
			t := p[0].(int32)
			if p[1] == hpProp {
				hpSeen[t] = true
			}
			if p[1] == mpProp {
				mpSeen[t] = true
			}
		}
		for _, t := range g.heals {
			if !hpSeen[t] {
				return nil, errf("第 %d 组 heal(%d) 没有 iHpPercent：只发 4 血条不会动", i+1, t)
			}
		}
		for _, t := range g.manas {
			if !mpSeen[t] {
				return nil, errf("第 %d 组 mana(%d) 没有 iMpPercent：只发 5 蓝条不会动", i+1, t)
			}
		}
	}

	out := []Cmd{{7, b.skillID}}
	if !b.noCast {
		out = append(out, Cmd{11, b.casterID}, Cmd{12, b.pos[0], b.pos[1]})
	}
	for _, g := range b.groups {
		out = append(out, Cmd{1})
		// 13 是施法动画与技能特效的唯一开关（tick 壳模式不带，见 MarkNoCast）
		if !b.noCast {
			out = append(out, Cmd{13, b.casterID, b.skillID, b.pos[0], b.pos[1]})
		}
		if len(g.hits) > 0 {
			c := Cmd{3}
			for _, t := range g.hits {
				c = append(c, t)
			}
			out = append(out, c)
		}
		for _, d := range g.damages {
			row := Cmd{d.Cmd, d.target, d.value, ""}
			if d.crit {
				row = append(row, "暴击")
			}
			out = append(out, row)
		}
		for _, p := range g.percents {
			out = append(out, Cmd{15, p[0], p[1], p[2]})
		}
		out = append(out, g.addons...)
		for _, t := range g.tips {
			out = append(out, Cmd{76, t.force, t.order, t.value, t.kind})
		}
		for _, s := range g.shapes {
			out = append(out, Cmd{80, s[0], s[1]})
		}
		// 40 即时添加战士：放在死亡行之前——客户端在同一动作组内先收 add_fighter_list
		// 建出新单位，再播放死亡/伤害（分裂：旧单位死、新单位入场的时序）。
		for _, f := range g.fighters {
			out = append(out, Cmd{40, f.FighterID, f.Name, f.Force, f.Order, f.ShapeID, f.NameColor})
		}
		for _, t := range g.dies {
			out = append(out, Cmd{50, t, "die"})
			if !b.keepBody[t] {
				out = append(out, Cmd{82, t})
			}
		}
		for _, t := range g.quits {
			out = append(out, Cmd{82, t})
		}
		for _, t := range g.escapes {
			out = append(out, Cmd{83, t})
		}
		out = append(out, Cmd{2})
	}
	out = append(out, Cmd{8})
	if boutEnd {
		out = append(out, Cmd{20}) // W6：只在最末一次
	}
	b.built = true
	return out, nil
}

func containsI32(xs []int32, v int32) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
func hasNegativeDamage(g *group, target int32) bool {
	for _, d := range g.damages {
		if d.target == target && d.value < 0 {
			return true
		}
	}
	return false
}
func hasHPZero(g *group, target int32) bool {
	for _, p := range g.percents {
		if p[0] == target && p[1] == hpProp {
			if v, ok := p[2].(int32); ok && v == 0 {
				return true
			}
		}
	}
	return false
}
func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
