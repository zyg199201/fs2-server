package handlers

import (
	skillpkg "fs2server/internal/skill"
	"testing"

	"fs2server"
)

// shajie_wumen_data_internal_test.go —— 任务 2「白眼娘编成与分裂树」数据不变量守卫。
//
// 口径来源：docs/superpowers/plans/sdd/task-2-brief.md 与设计稿 §7.3。
// 数据必须走 fs2server.LoadShajieFlowData()（embed 真文件 + 副本级校验），
// 不内联构造 ShajieFlowDataFile（内联构造 byName 为 nil，Copy 会返回 nil）。

// wumenUnit 把顶层 ShajieFlowUnit 与分裂 ShajieFlowSplitUnit 折成同一视图，便于统一遍历。
type wumenUnit struct {
	Name           string
	Order          int32
	HP             int32
	Skill          string
	Skills         []string
	SplitBoomRatio float64
	Split          []fs2server.ShajieFlowSplitUnit
}

func loadWumenFlow(t *testing.T) *fs2server.ShajieFlowDataFile {
	t.Helper()
	flow, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("LoadShajieFlowData: %v", err)
	}
	return flow
}

func findFight(t *testing.T, flow *fs2server.ShajieFlowDataFile, quest string) fs2server.ShajieFlowFight {
	t.Helper()
	fight, ok := flow.Fight("午门法场", quest)
	if !ok {
		t.Fatalf("未在副本「午门法场」找到战斗 %s", quest)
	}
	return fight
}

// countUnits 统计顶层（未递归分裂）名为 name、且在该难度出场的单位数。
func countUnits(fight fs2server.ShajieFlowFight, name, difficulty string) int {
	n := 0
	for _, u := range fight.Units {
		if u.Name == name && fs2server.ShajieUnitAllowed(u, difficulty) {
			n++
		}
	}
	return n
}

// splitLeaves 递归统计一棵分裂树里的叶节点（不再分裂的单位）数量。
func splitLeaves(splits []fs2server.ShajieFlowSplitUnit) int {
	n := 0
	for _, sp := range splits {
		if len(sp.Split) == 0 {
			n++
		} else {
			n += splitLeaves(sp.Split)
		}
	}
	return n
}

// splitLeafCount 统计顶层名为 name 的单位分裂出的叶节点（小小宝）总数。
func splitLeafCount(fight fs2server.ShajieFlowFight, name, difficulty string) int {
	n := 0
	for _, u := range fight.Units {
		if u.Name != name || !fs2server.ShajieUnitAllowed(u, difficulty) {
			continue
		}
		n += splitLeaves(u.Split)
	}
	return n
}

// allUnits 递归展开顶层单位与全部分裂单位，返回统一视图列表。
func allUnits(fight fs2server.ShajieFlowFight) []wumenUnit {
	var out []wumenUnit
	for _, u := range fight.Units {
		out = append(out, wumenUnit{
			Name: u.Name, Order: u.Order, HP: u.HP, Skill: u.Skill,
			Skills: u.Skills, SplitBoomRatio: u.SplitBoomRatio, Split: u.Split,
		})
		out = append(out, splitUnits(u.Split)...)
	}
	return out
}

func splitUnits(splits []fs2server.ShajieFlowSplitUnit) []wumenUnit {
	var out []wumenUnit
	for _, sp := range splits {
		out = append(out, wumenUnit{
			Name: sp.Name, Order: sp.Order, HP: sp.HP, Skill: sp.Skill,
			SplitBoomRatio: sp.SplitBoomRatio, Split: sp.Split,
		})
		out = append(out, splitUnits(sp.Split)...)
	}
	return out
}

// expandDifficulty 展开该难度实际出场的顶层单位及其完整分裂树，返回站位号与单位总数。
func expandDifficulty(fight fs2server.ShajieFlowFight, difficulty string) (orders []int32, total int) {
	for _, u := range fight.Units {
		if !fs2server.ShajieUnitAllowed(u, difficulty) {
			continue
		}
		orders = append(orders, u.Order)
		total++
		orders = append(orders, splitOrders(u.Split)...)
		total += splitCount(u.Split)
	}
	return orders, total
}

func splitOrders(splits []fs2server.ShajieFlowSplitUnit) []int32 {
	var orders []int32
	for _, sp := range splits {
		orders = append(orders, sp.Order)
		orders = append(orders, splitOrders(sp.Split)...)
	}
	return orders
}

func splitCount(splits []fs2server.ShajieFlowSplitUnit) int {
	n := 0
	for _, sp := range splits {
		n++
		n += splitCount(sp.Split)
	}
	return n
}

func TestWumenBaiyanSplitTreeInvariants(t *testing.T) {
	flow := loadWumenFlow(t)
	fight := findFight(t, flow, "sj_wmfcM005")

	// 1) 白眼娘：无敌 + 服输 + 主怪 + 不攻击（atk 0）+ 速度 50。
	b := fight.Units[0]
	if b.Name != "白眼娘" {
		t.Fatalf("Units[0]=%q want 白眼娘", b.Name)
	}
	if !b.Invincible || !b.Surrender || !b.Boss {
		t.Fatalf("白眼娘配置错: %+v", b)
	}
	if b.Atk != 0 || b.Def != 0 || b.Speed != 50 {
		t.Fatalf("白眼娘攻防速错: atk=%d def=%d speed=%d", b.Atk, b.Def, b.Speed)
	}

	// 2) 大宝数量：普通 1；困难 / 神话 2。
	if n := countUnits(fight, "大宝", "普通"); n != 1 {
		t.Fatalf("普通大宝=%d want 1", n)
	}
	if n := countUnits(fight, "大宝", "困难"); n != 2 {
		t.Fatalf("困难大宝=%d want 2", n)
	}
	if n := countUnits(fight, "大宝", "神话"); n != 2 {
		t.Fatalf("神话大宝=%d want 2", n)
	}

	// 3) 分裂树叶规模：神话 2 大宝 × 2 小宝 × 4 小小宝 = 16 只小小宝（>=14）。
	if got := splitLeafCount(fight, "大宝", "神话"); got < 14 {
		t.Fatalf("神话小小宝太少: %d want >=14", got)
	}
	if got := splitLeafCount(fight, "大宝", "神话"); got != 16 {
		t.Fatalf("神话小小宝=%d want 16", got)
	}

	// 4) 爆炸比例：凡 >0 必须等于 0.1 且 <=1；大宝/小宝/小小宝每个节点都必须带 0.1。
	for _, u := range allUnits(fight) {
		if u.SplitBoomRatio > 0 && u.SplitBoomRatio != 0.1 {
			t.Fatalf("%s 爆炸比例 %v want 0.1", u.Name, u.SplitBoomRatio)
		}
		if u.SplitBoomRatio > 1 {
			t.Fatalf("%s 爆炸比例 %v 越界", u.Name, u.SplitBoomRatio)
		}
		switch u.Name {
		case "大宝", "小宝", "小小宝":
			if u.SplitBoomRatio != 0.1 {
				t.Fatalf("%s(order %d) 缺 split_boom_ratio 0.1，实得 %v", u.Name, u.Order, u.SplitBoomRatio)
			}
		}
	}

	// 5) 技能 id 必须能在 skills_data.json 解析成真技能（非 passive）；
	//    解析不出会退化为占位 EnemySkill{ID:sid}（Name 为空）。
	skillData, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	resolveSkill := func(id string) bool {
		if id == "" {
			return true
		}
		sk, ok := skillData.ByID[id]
		return ok && !sk.Passive
	}
	for _, u := range allUnits(fight) {
		if !resolveSkill(u.Skill) {
			t.Fatalf("分裂单位 %q 的技能 id %q 解析不出或为被动技能", u.Name, u.Skill)
		}
		for _, sid := range u.Skills {
			if !resolveSkill(sid) {
				t.Fatalf("单位 %q 的技能 id %q 解析不出或为被动技能", u.Name, sid)
			}
		}
	}

	// BuildShajieFightEnemies 产出的技能数必须与数据列的数量一致，且每条 Name 非空。
	for _, diff := range []string{"普通", "困难", "神话"} {
		enemies, ok := fs2server.BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM005", diff)
		if !ok {
			t.Fatalf("%s 编成返回 ok=false", diff)
		}
		// 按难度过滤后的顶层单位顺序与 enemies 一一对应。
		wantUnits := make([]fs2server.ShajieFlowUnit, 0, len(fight.Units))
		for _, u := range fight.Units {
			if fs2server.ShajieUnitAllowed(u, diff) {
				wantUnits = append(wantUnits, u)
			}
		}
		if len(enemies) != len(wantUnits) {
			t.Fatalf("%s 编成单位数=%d want %d", diff, len(enemies), len(wantUnits))
		}
		for i, e := range enemies {
			wu := wantUnits[i]
			if len(e.Skills) != len(wu.Skills) {
				t.Fatalf("%s %s 技能数=%d want %d", diff, e.Name, len(e.Skills), len(wu.Skills))
			}
			for _, sk := range e.Skills {
				if sk.Name == "" {
					t.Fatalf("%s %s 技能 %q 解析失败（占位空技能）", diff, e.Name, sk.ID)
				}
			}
		}
	}

	// 6) 站位：顶层 + 全部递归分裂的 order 都在 1..24；同难度展开后不得重复，单位总数 <=24。
	for _, diff := range []string{"普通", "困难", "神话"} {
		orders, total := expandDifficulty(fight, diff)
		if total > 24 {
			t.Fatalf("%s 同场单位数=%d want <=24", diff, total)
		}
		seen := map[int32]bool{}
		for _, o := range orders {
			if o < 1 || o > 24 {
				t.Fatalf("%s order=%d 越界（1..24）", diff, o)
			}
			if seen[o] {
				t.Fatalf("%s order=%d 重复（目标寻址会打空）", diff, o)
			}
			seen[o] = true
		}
	}

	// 7) HP 三难度齐全：顶层单位 UnitHP 三难度都 ok；每个分裂单位 hp>0。
	for _, diff := range []string{"普通", "困难", "神话"} {
		for _, u := range fight.Units {
			if _, ok := fight.UnitHP(u, diff); !ok {
				t.Fatalf("顶层单位 %q 在难度 %q 缺 HP", u.Name, diff)
			}
		}
	}
	walkSplitCheckHP(fight, t)
}

// walkSplitCheckHP 递归校验所有分裂单位 hp>0。
func walkSplitCheckHP(fight fs2server.ShajieFlowFight, t *testing.T) {
	var walk func(splits []fs2server.ShajieFlowSplitUnit)
	walk = func(splits []fs2server.ShajieFlowSplitUnit) {
		for _, sp := range splits {
			if sp.HP <= 0 {
				t.Fatalf("分裂单位 %q hp=%d want >0", sp.Name, sp.HP)
			}
			walk(sp.Split)
		}
	}
	for _, u := range fight.Units {
		walk(u.Split)
	}
}

// findUnit 按名字在顶层编成里取一个单位；找不到直接失败（重名取第一只）。
func findUnit(t *testing.T, fight fs2server.ShajieFlowFight, name string) fs2server.ShajieFlowUnit {
	t.Helper()
	for _, u := range fight.Units {
		if u.Name == name {
			return u
		}
	}
	t.Fatalf("编成里找不到单位 %q", name)
	return fs2server.ShajieFlowUnit{}
}

// findUnits 按名字收集顶层编成里的全部单位。
func findUnits(fight fs2server.ShajieFlowFight, name string) []fs2server.ShajieFlowUnit {
	var out []fs2server.ShajieFlowUnit
	for _, u := range fight.Units {
		if u.Name == name {
			out = append(out, u)
		}
	}
	return out
}

// TestWumenJianzhanguanRoster：任务 3「监斩官编成」数据不变量守卫。
// 口径来源：task-3-brief.md 与设计稿 §9.3。监斩官 1 / 刽子手 2 / 屠夫 1 / 刀斧手 4 / 殿下 2；
// 殿下站敌方阵列（order 12/14）、外形 32005、保护单位、不带攻击。
func TestWumenJianzhanguanRoster(t *testing.T) {
	flow := loadWumenFlow(t)
	fight := findFight(t, flow, "sj_wmfcM008")

	// 1) 数量：三难度同值。
	want := map[string]int{"监斩官": 1, "刽子手": 2, "屠夫": 1, "刀斧手": 4, "殿下": 2}
	for _, diff := range []string{"普通", "困难", "神话"} {
		for name, n := range want {
			if got := countUnits(fight, name, diff); got != n {
				t.Fatalf("%s 难度 %s 数量=%d want %d", diff, name, got, n)
			}
		}
	}

	// 2) 殿下：外形 32005（西岐少年将军，不是 32011 杨森）、保护单位、不带攻击/技能。
	princeOrders := map[int32]bool{12: true, 14: true}
	princes := findUnits(fight, "殿下")
	if len(princes) != 2 {
		t.Fatalf("殿下数=%d want 2", len(princes))
	}
	for _, u := range princes {
		if u.Shape != 32005 {
			t.Fatalf("殿下外形=%d want 32005", u.Shape)
		}
		if u.Role != "protected" || u.Atk != 0 || len(u.Skills) != 0 || u.Skill != "" {
			t.Fatalf("殿下必须是站桩不出手的保护单位: %+v", u)
		}
		if !princeOrders[u.Order] {
			t.Fatalf("殿下 order=%d want ∈ {12,14}", u.Order)
		}
	}

	// 3) 监斩官：攻分档 1400/1800/2200、防分档 500/700/900、速 50、服输 + 延迟 1 回合、主怪。
	boss := findUnit(t, fight, "监斩官")
	if boss.Atk != 1400 {
		t.Fatalf("监斩官 Atk=%d want 1400", boss.Atk)
	}
	if boss.AtkByDifficulty["普通"] != 1400 || boss.AtkByDifficulty["困难"] != 1800 || boss.AtkByDifficulty["神话"] != 2200 {
		t.Fatalf("监斩官 AtkByDifficulty=%+v want 1400/1800/2200", boss.AtkByDifficulty)
	}
	if boss.DefByDifficulty["普通"] != 500 || boss.DefByDifficulty["困难"] != 700 || boss.DefByDifficulty["神话"] != 900 {
		t.Fatalf("监斩官 DefByDifficulty=%+v want 500/700/900", boss.DefByDifficulty)
	}
	if boss.Speed != 50 {
		t.Fatalf("监斩官 Speed=%d want 50", boss.Speed)
	}
	if !boss.Surrender || boss.SurrenderDelayTurns != 1 || !boss.Boss {
		t.Fatalf("监斩官服输/延迟/主怪标记错: %+v", boss)
	}

	// 4) 刽子手：order 8/18、50% 血变身 24005、攻分档 800/1000/1200、防 300、速 60。
	executioners := findUnits(fight, "刽子手")
	if len(executioners) != 2 {
		t.Fatalf("刽子手数=%d want 2", len(executioners))
	}
	exeOrders := map[int32]bool{8: true, 18: true}
	for _, u := range executioners {
		if !exeOrders[u.Order] {
			t.Fatalf("刽子手 order=%d want ∈ {8,18}", u.Order)
		}
		if u.Transform == nil || u.Transform.ResID != 24005 || u.Transform.HPRatio != 0.5 {
			t.Fatalf("刽子手变身配置错: %+v", u.Transform)
		}
		if u.AtkByDifficulty["普通"] != 800 || u.AtkByDifficulty["困难"] != 1000 || u.AtkByDifficulty["神话"] != 1200 {
			t.Fatalf("刽子手 AtkByDifficulty=%+v want 800/1000/1200", u.AtkByDifficulty)
		}
		if u.Def != 300 || u.Speed != 60 {
			t.Fatalf("刽子手 Def=%d Speed=%d want 300/60", u.Def, u.Speed)
		}
	}

	// 5) 屠夫 order 3；刀斧手 order 7/9/17/19（各一只）。
	butcher := findUnit(t, fight, "屠夫")
	if butcher.Order != 3 {
		t.Fatalf("屠夫 order=%d want 3", butcher.Order)
	}
	if butcher.AtkByDifficulty["普通"] != 600 || butcher.AtkByDifficulty["困难"] != 750 || butcher.AtkByDifficulty["神话"] != 900 {
		t.Fatalf("屠夫 AtkByDifficulty=%+v want 600/750/900", butcher.AtkByDifficulty)
	}
	if butcher.Def != 400 || butcher.Speed != 25 {
		t.Fatalf("屠夫 Def=%d Speed=%d want 400/25", butcher.Def, butcher.Speed)
	}
	axemen := findUnits(fight, "刀斧手")
	if len(axemen) != 4 {
		t.Fatalf("刀斧手数=%d want 4", len(axemen))
	}
	axeOrders := map[int32]bool{7: true, 9: true, 17: true, 19: true}
	for _, u := range axemen {
		if !axeOrders[u.Order] {
			t.Fatalf("刀斧手 order=%d want ∈ {7,9,17,19}", u.Order)
		}
		if u.AtkByDifficulty["普通"] != 450 || u.AtkByDifficulty["困难"] != 550 || u.AtkByDifficulty["神话"] != 650 {
			t.Fatalf("刀斧手 AtkByDifficulty=%+v want 450/550/650", u.AtkByDifficulty)
		}
		if u.Def != 150 || u.Speed != 40 {
			t.Fatalf("刀斧手 Def=%d Speed=%d want 150/40", u.Def, u.Speed)
		}
	}

	// 6) 站位守卫：三难度各 10 个单位，order 落在 1..24，无重复。
	for _, diff := range []string{"普通", "困难", "神话"} {
		orders, total := expandDifficulty(fight, diff)
		if total != 10 {
			t.Fatalf("%s 单位总数=%d want 10", diff, total)
		}
		seen := map[int32]bool{}
		for _, o := range orders {
			if o < 1 || o > 24 {
				t.Fatalf("%s order=%d 越界（1..24）", diff, o)
			}
			if seen[o] {
				t.Fatalf("%s order=%d 重复", diff, o)
			}
			seen[o] = true
		}
	}

	// 7) HP：三难度每个顶层单位都能解析出权威 HP。
	for _, diff := range []string{"普通", "困难", "神话"} {
		for _, u := range fight.Units {
			if _, ok := fight.UnitHP(u, diff); !ok {
				t.Fatalf("顶层单位 %q 在难度 %q 缺 HP", u.Name, diff)
			}
		}
	}

	// 8) 技能：非空 id 必须在 skills_data.json 命中且非被动。
	skillData, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	resolveSkill := func(id string) bool {
		if id == "" {
			return true
		}
		sk, ok := skillData.ByID[id]
		return ok && !sk.Passive
	}
	for _, u := range fight.Units {
		if !resolveSkill(u.Skill) {
			t.Fatalf("单位 %q 技能 id %q 解析不出或为被动", u.Name, u.Skill)
		}
		for _, sid := range u.Skills {
			if !resolveSkill(sid) {
				t.Fatalf("单位 %q 技能 id %q 解析不出或为被动", u.Name, sid)
			}
		}
	}

	// 9) 桥接：三难度 BuildShajieFightEnemies 产出 10 个敌人，延迟/保护/变身/速度透传正确。
	for _, diff := range []string{"普通", "困难", "神话"} {
		enemies, ok := fs2server.BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM008", diff)
		if !ok {
			t.Fatalf("%s 编成返回 ok=false", diff)
		}
		if len(enemies) != 10 {
			t.Fatalf("%s 桥接单位数=%d want 10", diff, len(enemies))
		}
		if enemies[0].Name != "监斩官" || enemies[0].SurrenderDelay != 1 {
			t.Fatalf("%s 监斩官 SurrenderDelay=%d name=%q", diff, enemies[0].SurrenderDelay, enemies[0].Name)
		}
		if enemies[0].SpeedOverride != 50 {
			t.Fatalf("%s 监斩官 SpeedOverride=%d want 50", diff, enemies[0].SpeedOverride)
		}
		protectedN := 0
		for _, e := range enemies {
			if e.Protected {
				protectedN++
				if e.Shape != 32005 || e.Attack != 0 {
					t.Fatalf("%s 殿下=%+v want 32005 / Attack 0", diff, e)
				}
			}
		}
		if protectedN != 2 {
			t.Fatalf("%s 保护单位数=%d want 2", diff, protectedN)
		}
		exeN := 0
		for _, e := range enemies {
			if e.Name == "刽子手" {
				exeN++
				if e.TransformResID != 24005 || e.SpeedOverride != 60 {
					t.Fatalf("%s 刽子手=%+v want TransformResID 24005 / SpeedOverride 60", diff, e)
				}
			}
		}
		if exeN != 2 {
			t.Fatalf("%s 刽子手数=%d want 2", diff, exeN)
		}
	}
}
