package fs2server

// ability_internal_test.go —— 实力值计算的离线断言。
//
// 对应设计文档 docs/superpowers/specs/2026-12-08-实力值计算与显示-design.md §7。
// 期望值一律按配置权重动态算，不写死数字（历次教训：写死会把错误口径钉成规格）。

import (
	"fs2server/internal/config"
	"strings"
	"testing"
	"testing/fstest"
)

// 断言 1：配置加载 —— 三套权重齐全、非负、至少一条非零；非法配置拒绝加载。
func TestAbilityConfigLoadAndValidate(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Fatalf("ability_config.json 加载失败: %v", abilityConfigErr)
	}
	for name, w := range map[string]AbilityWeights{"hero": cfg.Hero.Weights, "summon": cfg.Summon.Weights, "fabao": cfg.Fabao.Weights} {
		if len(w) == 0 {
			t.Errorf("%s 权重表为空", name)
			continue
		}
		nonZero := false
		for attr, v := range w {
			if v < 0 {
				t.Errorf("%s 权重 %s=%v 为负", name, attr, v)
			}
			if v > 0 {
				nonZero = true
			}
		}
		if !nonZero {
			t.Errorf("%s 权重全为 0", name)
		}
	}

	// 非法样例：空权重 / 负权重 / 全零 / 负基数 → 一律拒绝
	bad := map[string]string{
		"空权重":   `{"hero":{"weights":{}},"summon":{"weights":{"iAttack":1}},"fabao":{"weights":{"iAttack":1}}}`,
		"负权重":   `{"hero":{"weights":{"iAttack":-1}},"summon":{"weights":{"iAttack":1}},"fabao":{"weights":{"iAttack":1}}}`,
		"全零":    `{"hero":{"weights":{"iAttack":0}},"summon":{"weights":{"iAttack":1}},"fabao":{"weights":{"iAttack":1}}}`,
		"负基数":   `{"hero":{"weights":{"iAttack":1}},"summon":{"weights":{"iAttack":1}},"fabao":{"jingjie_base":-1,"weights":{"iAttack":1}}}`,
		"空JSON": `{}`,
	}
	for name, raw := range bad {
		fsys := fstest.MapFS{"embed/data/ability_config.json": &fstest.MapFile{Data: []byte(raw)}}
		if _, err := loadAbilityConfigFromFS(fsys); err == nil {
			t.Errorf("非法配置「%s」应拒绝加载", name)
		}
	}
}

// 断言 2：AbilityOf 加权正确（手工算），四舍五入取整。
func TestAbilityOfWeightedSum(t *testing.T) {
	w := AbilityWeights{"iAttack": 1.0, "iDefence": 0.5, "iSpeed": 2.0}
	attrs := map[string]uint64{"iAttack": 1000, "iDefence": 400, "iSpeed": 30}
	// 1000*1 + 400*0.5 + 30*2 = 1000+200+60 = 1260
	if got := AbilityOf(w, attrs, 0); got != 1260 {
		t.Errorf("加权和=%d，期望 1260", got)
	}
	// 四舍五入：333*1.5 = 499.5 → 500
	if got := AbilityOf(AbilityWeights{"iAttack": 1.5}, map[string]uint64{"iAttack": 333}, 0); got != 500 {
		t.Errorf("499.5 应四舍五入为 500，实得 %d", got)
	}
}

// 断言 3：权重表里出现但属性缺失的项按 0 计，不 panic。
func TestAbilityOfMissingAttrSafe(t *testing.T) {
	w := AbilityWeights{"iAttack": 1.0, "iNotExist": 9.0}
	if got := AbilityOf(w, map[string]uint64{"iAttack": 100}, 0); got != 100 {
		t.Errorf("缺失属性应按 0 计，得 %d（期望 100）", got)
	}
	// 属性表为空 / 权重表为空 → 返回兜底值
	if got := AbilityOf(w, nil, 7); got != 7 {
		t.Errorf("空属性表应回兜底 7，实得 %d", got)
	}
	if got := AbilityOf(nil, map[string]uint64{"iAttack": 1}, 7); got != 7 {
		t.Errorf("空权重表应回兜底 7，实得 %d", got)
	}
}

// 断言 4：结果为 0 或负时返回 base；单属性负值按 0 计。
func TestAbilityOfClampsToBase(t *testing.T) {
	w := AbilityWeights{"iAttack": 1.0}
	if got := AbilityOf(w, map[string]uint64{}, 42); got != 42 {
		t.Errorf("无属性应回兜底 42，实得 %d", got)
	}
	// 单属性负值不把整体拉成负数
	got := AbilityOfSigned(w, map[string]int64{"iAttack": -500}, 99)
	if got != 99 {
		t.Errorf("负属性应回兜底 99，实得 %d", got)
	}
	// 正负混合：只算正值
	got = AbilityOfSigned(w, map[string]int64{"iAttack": 300}, 99)
	if got != 300 {
		t.Errorf("正值属性应得 300，实得 %d", got)
	}
}

// 断言 5：人物 CharAttributes 含 iAbility，且随属性变化（装备/心法加成计入）。
func TestHeroAbilityInCharAttributes(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Skip("配置不可用")
	}
	st := &PlayerState{
		UID: 1, Name: "n", Level: 60, JIngjie: 3,
		Attrs: map[string]uint64{"iAttack": 1200, "iDefence": 300, "iSpeed": 300, "iHpMax": 5000},
	}
	id, ok := config.PropNameToID("iAbility")
	if !ok {
		t.Fatal("prop_rule 里没有 iAbility —— 客户端面板读不到")
	}

	values := CharAttributes(st)
	got := int32(-1)
	for _, kv := range values {
		if kv[0] == id {
			got = kv[1]
		}
	}
	if got < 0 {
		t.Fatal("CharAttributes 未含 iAbility")
	}
	// 与对同一批属性独立求加权的结果一致（自洽，不写死数字）
	want := HeroAbility(cfg, valuesWithoutIntent(values, id))
	if got != want {
		t.Errorf("iAbility=%d，独立求值=%d", got, want)
	}
	if got <= 0 {
		t.Errorf("实力值应大于 0，实得 %d", got)
	}

	// 加一块属性 → 实力必须变大（证明随属性变化，且含合并后的属性）
	st2 := &PlayerState{
		UID: 1, Name: "n", Level: 60, JIngjie: 3,
		Attrs: map[string]uint64{"iAttack": 1200, "iDefence": 300, "iSpeed": 300, "iHpMax": 5000, "iQiangdi": 800},
	}
	var got2 int32 = -1
	for _, kv := range CharAttributes(st2) {
		if kv[0] == id {
			got2 = kv[1]
		}
	}
	if got2 <= got {
		t.Errorf("加了 iQiangdi=800 后实力应变大：%d → %d", got, got2)
	}
}

// valuesWithoutIntent 去掉 iAbility 项，供自洽比对（避免拿含结果的列表再算一遍）。
func valuesWithoutIntent(values [][2]int32, abilityID int32) [][2]int32 {
	out := make([][2]int32, 0, len(values))
	for _, kv := range values {
		if kv[0] == abilityID {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// 断言 6/7/11：灵兽实力 = 基础属性 + 已激活技能增量；激活变大、取消回落、
// 负增量计入且不为负；与面板属性同源。
func TestSummonAbilityFollowsActiveSkills(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Skip("配置不可用")
	}
	sp := NewSummonInstance(1, 11011)
	sp.Grade = 60
	ApplySummonGrowth(&sp)
	s := &sp

	// 未激活基线：清空 Skills 后再算。注意天生技与「技能收集奖励」是常驻的
	// （收集奖励按技能库条目数自动发档，不占孔位、与激活无关），所以基线
	// 必须带上它们，否则会把常驻增量误判成「激活贡献」。
	s.Skills = nil
	base := summonAttrs(s)
	noSkill := SummonAbility(cfg, base, SummonPanelAttrs(s))
	if noSkill <= 0 {
		t.Fatalf("裸灵兽实力应大于 0，实得 %d", noSkill)
	}

	// 激活一个加属性的被动（地载 11x → iQiangdi）
	full, ok := SummonSkillFullIDAt("11", s.Jingjie)
	if !ok {
		t.Skip("配置里没有 base 11（地载），换样例")
	}
	s.Skills = []string{full}
	mods := SummonPanelAttrs(s)
	withSkill := SummonAbility(cfg, base, mods)
	if withSkill <= noSkill {
		t.Errorf("激活加属性被动后实力应变大：%d → %d", noSkill, withSkill)
	}

	// 与面板属性同源：面板叠加用的 mods 必须就是这里用的 mods
	if v, ok := mods["iQiangdi"]; !ok || v <= 0 {
		t.Errorf("mods 应含 iQiangdi 正增量，实得 %v", mods)
	}

	// 取消激活 → 回落
	s.Skills = nil
	after := SummonAbility(cfg, base, SummonPanelAttrs(s))
	if after != noSkill {
		t.Errorf("取消激活后实力应回落为 %d，实得 %d", noSkill, after)
	}

	// 负增量：单个属性为负时按 0 计，整体不出现负数
	neg := SummonAbility(cfg, map[string]uint64{"iAttack": 100}, map[string]int64{"iAttack": -1000})
	if neg < 0 {
		t.Errorf("负增量不应产生负实力，实得 %d", neg)
	}
}

// 断言 8：法宝 iprop 含 key=48；Props 为空时实力 = 境界基数×境界。
func TestFabaoAbilityUsesJingjieBase(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Skip("配置不可用")
	}
	f := NewFabaoInstance(1)
	f.Jingjie = 3
	got := FabaoAbility(cfg, f.Props, f.Jingjie)
	want := cfg.Fabao.JingjieBase * 3
	if got != want {
		t.Errorf("Props 为空时实力应为 境界基数×境界=%d，实得 %d", want, got)
	}
	// Props 有值时在基数上叠加
	f.Props[1] = 500 // fabao_prop_rule 第 1 位 = iAttack
	if got2 := FabaoAbility(cfg, f.Props, f.Jingjie); got2 <= got {
		t.Errorf("Props 有值后实力应变大：%d → %d", got, got2)
	}
	if id := FabaoPropIDToName(1); id != "iAttack" {
		t.Errorf("fabao_prop_rule 第 1 位应为 iAttack，实得 %q", id)
	}
}

// 断言 9：存档字段不被改写 —— 三处取值都是纯函数，不能副作用到实例。
func TestAbilityDoesNotMutateState(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Skip("配置不可用")
	}
	st := &PlayerState{
		UID: 1, Name: "n", Level: 60, JIngjie: 3,
		Attrs: map[string]uint64{"iAttack": 1200, "iQiangdi": 800},
	}
	before := map[string]uint64{}
	for k, v := range st.Attrs {
		before[k] = v
	}
	CharAttributes(st)
	for k, v := range before {
		if st.Attrs[k] != v {
			t.Errorf("人物属性 %s 被改写：%d → %d", k, v, st.Attrs[k])
		}
	}

	sp := NewSummonInstance(1, 11011)
	sp.Grade = 60
	ApplySummonGrowth(&sp)
	s := &sp
	attBefore, qdBefore := s.Att, s.QiangDi
	s.Skills = []string{"113"}
	SummonAbility(cfg, summonAttrs(s), SummonPanelAttrs(s))
	if s.Att != attBefore || s.QiangDi != qdBefore {
		t.Errorf("灵兽属性被改写：Att %d→%d, QiangDi %d→%d", attBefore, s.Att, qdBefore, s.QiangDi)
	}

	f := NewFabaoInstance(1)
	f.Jingjie = 2
	f.Props[1] = 300
	FabaoAbility(cfg, f.Props, f.Jingjie)
	if f.Props[1] != 300 || f.Jingjie != 2 {
		t.Errorf("法宝实例被改写：Props[1]=%d Jingjie=%d", f.Props[1], f.Jingjie)
	}
}

// 断言 10（数值侧）：406 fightpoint 非零，且激活技能后变大。
func TestSummonFightPointInPayload(t *testing.T) {
	sp := NewSummonInstance(1, 11011)
	sp.Grade = 60
	ApplySummonGrowth(&sp)
	s := &sp

	m := BuildSummonStructMap(s)
	fp, ok := m["fightpoint"].(int32)
	if !ok || fp <= 0 {
		t.Fatalf("406 fightpoint 应为正数，实得 %v", m["fightpoint"])
	}

	full, ok := SummonSkillFullIDAt("11", s.Jingjie)
	if !ok {
		t.Skip("配置里没有 base 11")
	}
	s.Skills = []string{full}
	m2 := BuildSummonStructMap(s)
	fp2 := m2["fightpoint"].(int32)
	if fp2 <= fp {
		t.Errorf("激活加属性被动后 fightpoint 应变大：%d → %d", fp, fp2)
	}
	// 同源：属性字段与 fightpoint 来自同一份 mods，二者同时变大
	if m2["qiangdi"].(int32) <= m["qiangdi"].(int32) {
		t.Errorf("属性字段未同步变大，说明与实力口径分叉")
	}
}

// 断言 13：属性 ID 必须含 nil 占位（防回归）。
//
// prop_rule.go 早先按「引号条目序号」编号，跳过了 nil —— data_prop_rule 在 iTili
// 之后有两个 nil，导致其后的属性整体偏 2 位：iAbility 被算成 54（客户端读作
// iQuankang「全抗」），实力值会显示到错误的面板位置。已改为按位置编号。
// 靠前的属性（nil 之前）修前修后不变，一并锁住。
func TestPropIDsAccountForNil(t *testing.T) {
	cases := []struct {
		name string
		want int32
	}{
		{"iHpMax", 25},   // nil 之前，与硬编码 propIHpMax 一致
		{"iAttack", 27},  // nil 之前，与硬编码 propIAttack 一致
		{"iTili", 48},    // nil 之前最后一批
		{"iAbility", 56}, // nil 之后，客户端实力栏位
	}
	for _, c := range cases {
		id, ok := config.PropNameToID(c.name)
		if !ok || id != c.want {
			t.Errorf("%s → %d (ok=%v)，期望 %d（含 nil 占位计数）", c.name, id, ok, c.want)
		}
		if got := config.PropIDToName(c.want); got != c.name {
			t.Errorf("反查 %d → %q，期望 %q", c.want, got, c.name)
		}
	}
	// 法宝属性表同口径；iFightPoint 是法宝面板实力栏
	if got := FabaoPropNameToID("iFightPoint"); got != 45 {
		t.Errorf("法宝 iFightPoint → %d，期望 45", got)
	}
	if got := FabaoPropNameToID("iAttack"); got != 1 {
		t.Errorf("法宝 iAttack → %d，期望 1", got)
	}
}

// 断言 12：配置 JSON 里的权重名都必须是 prop_rule 认识的属性名
// （写错名字不会报错但会静默不算，属静默失效，必须拦）。
func TestAbilityWeightNamesKnown(t *testing.T) {
	cfg := LoadAbilityConfig()
	if cfg == nil {
		t.Skip("配置不可用")
	}
	unknown := []string{}
	for name, w := range map[string]AbilityWeights{"hero": cfg.Hero.Weights, "summon": cfg.Summon.Weights, "fabao": cfg.Fabao.Weights} {
		for attr := range w {
			okProp := false
			if _, ok := config.PropNameToID(attr); ok {
				okProp = true
			}
			// 法宝属性名走 fabao_prop_rule
			if name == "fabao" {
				for k := int32(1); k <= 200; k++ {
					if FabaoPropIDToName(k) == attr {
						okProp = true
						break
					}
				}
			}
			if !okProp {
				unknown = append(unknown, name+"."+attr)
			}
		}
	}
	if len(unknown) > 0 {
		t.Errorf("权重表里有无法解析的属性名（会被静默忽略）: %s", strings.Join(unknown, ", "))
	}
}
