package handlers

// summon_skill_form_internal_test.go —— 465/464 写入形态的离线断言。
//
// 客户端对三个数组的处理**并不一致**（net/summon.lua:113-131）：
//
//	SkillLib      → 客户端先 `.. "1"`，面板再 string.sub(id,1,-2) 砍位 → 服务端必须发 **base**
//	Skills        → 客户端直接 tSkillList = Skills，面板砍位反查     → 服务端必须发 **完整 id**
//	TalentSkills  → 同 Skills                                        → 完整 id
//
// 所以「三数组统一形态」是错的（2026-12-08 我犯过一次，导致孔位全部未开启、
// 玩家既激活不了也取消不了）。下面锁住这个分工。

import (
	"testing"

	"fs2server"
)

// wantFull 按 fixture 灵兽的境界取档，算出「服务端应写入 Skills 的完整 id」。
// fixture 的 Grade=10 → 境界 1；这里显式走 SummonJingjieByGrade，避免写死档位。
func wantFull(t *testing.T, base string) string {
	t.Helper()
	full, ok := fs2server.SummonSkillFullIDAt(base, fs2server.SummonJingjieByGrade(10))
	if !ok {
		t.Skipf("配置里 base %q 在境界 %d 没有可用档，换样例", base, fs2server.SummonJingjieByGrade(10))
	}
	return full
}

// 断言 6：465 激活写入的是**按境界取档的完整 id**，不是客户端传来的 base。
func TestActiveSkillStoresLibraryFullID(t *testing.T) {
	want := wantFull(t, "39")
	// 技能库为 base 形态（正确口径）；客户端 summon_skill_panel.lua:520 传 skill_info.base_id="39"。
	h, st, a := newSkillFixture(t, []string{"39"}, 1000)
	h.handleActiveSkill(a, 1, "39")

	got := st.Summons[0].Skills
	if len(got) != 1 || got[0] != want {
		t.Fatalf("465 应写入完整 id %q，实得 %v —— 存 base 会让已激活栏砍位后显示成别的技能", want, got)
	}
	if got[0] == "39" {
		t.Fatalf("465 退化成写 base：%v（客户端不拼 1，砍位得 \"\"）", got)
	}
	if st.Yuanbao != 912 {
		t.Fatalf("应扣 88 元宝，实得 %d", st.Yuanbao)
	}
}

// 断言 6b：写入完整 id 后，再次传 base 必须能命中并取消激活（否则玩家取消不掉）。
//
// 取消的落地形态是**栏位置空**，不是删元素（见 6c）。
func TestActiveSkillToggleWithBaseAgainstFullIDLib(t *testing.T) {
	want := wantFull(t, "39")
	h, st, a := newSkillFixture(t, []string{"39"}, 1000)
	h.handleActiveSkill(a, 1, "39") // 激活 → Skills=[want]
	if len(st.Summons[0].Skills) != 1 || st.Summons[0].Skills[0] != want {
		t.Fatalf("首次激活失败：%v", st.Summons[0].Skills)
	}
	h.handleActiveSkill(a, 1, "39") // 再传同一 base → 应识别为已激活并取消
	if len(st.Summons[0].Skills) != 1 || st.Summons[0].Skills[0] != "" {
		t.Fatalf("传 base 未能命中完整 id 的已激活项，或误删了栏位：Skills=%v", st.Summons[0].Skills)
	}
	// 取消激活不额外扣元宝（只第一次扣）。
	if st.Yuanbao != 912 {
		t.Fatalf("取消激活不应再扣元宝，实得 %d", st.Yuanbao)
	}
}

// 断言 6e：465 拒绝激活**天生技**——天生技常驻生效、不占孔位（用户口径 2026-12-14），
// 激活它只会白扣 88 元宝并白占一个孔位，入口必须直接挡掉且不扣款。
func TestActiveSkillRejectsBirthSkill(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"611"}, 1000) // 11011 刺灵(仙灵) 的天生技 base
	h.handleActiveSkill(a, 1, "611")

	if got := st.Summons[0].Skills; len(got) != 0 {
		t.Fatalf("天生技不应被写进孔位，Skills=%v", got)
	}
	if st.Yuanbao != 1000 {
		t.Fatalf("拒绝时不得扣元宝，实得 %d", st.Yuanbao)
	}
}

// 客户端 summon_skill_change_panel.update_skill 是按 skill_list[i] 的下标逐个渲染
// 栏位的，删元素会让后面的技能整体前移一格，拖拽指定栏位（464 slot=idx）的语义
// 也就跟着乱了。与 464 取消激活统一为置空串。
func TestActiveSkillUnactiveKeepsSlotPositions(t *testing.T) {
	f39 := wantFull(t, "39")
	f618 := wantFull(t, "618")
	f645 := wantFull(t, "645")
	h, st, a := newSkillFixture(t, []string{"39", "618", "645"}, 10000)
	h.handleActiveSkill(a, 1, "39")
	h.handleActiveSkill(a, 1, "618")
	h.handleActiveSkill(a, 1, "645")
	if got := st.Summons[0].Skills; len(got) != 3 || got[0] != f39 || got[1] != f618 || got[2] != f645 {
		t.Fatalf("前置条件：应激活 3 个且各占一格，Skills=%v", got)
	}
	h.handleActiveSkill(a, 1, "618") // 取消中间那个

	got := st.Summons[0].Skills
	if len(got) != 3 {
		t.Fatalf("取消后必须保留 3 个栏位（置空而非删元素），实得 %v", got)
	}
	if got[0] != f39 || got[1] != "" || got[2] != f645 {
		t.Fatalf("后面的技能不应前移，期望 [%q \"\" %q]，实得 %v", f39, f645, got)
	}
}

// 断言 6d：取档失败（库里是配置没有的 base）不得阻断激活 —— 回退写库内原值。
//
// 「点不动」比「显示错位」严重得多，更不能吞掉一次已付费的激活。
func TestActiveSkillFallsBackWhenNoLevel(t *testing.T) {
	const bogus = "zzzz_not_in_config"
	h, st, a := newSkillFixture(t, []string{bogus}, 1000)
	h.handleActiveSkill(a, 1, bogus)

	got := st.Summons[0].Skills
	if len(got) != 1 || got[0] != bogus {
		t.Fatalf("取档失败应回退写库内原值，实得 %v", got)
	}
	if st.Yuanbao != 912 {
		t.Fatalf("回退路径也应正常扣款（不阻断玩家），实得 %d", st.Yuanbao)
	}
}

// 断言 7c：464 的 slot 是**客户端孔位序号（1-based）**，必须换算成 Skills 下标。
//
// 回归场景（2026-12-08 用户报告「拖到缘生境界的孔，技能却激活到别的境界孔」）：
// 客户端 summon_skill_panel.lua:1013 `skill_wnd.idx = i`（i 走 1..10），拖拽时
// 原样发上来（:1225）；Skills 下发后 Lua 侧也是 1-based → 孔位 i ↔ Skills[i-1]。
// 旧实现 `target := int(slot)` 整体错一格（拖孔位 1 写进 Skills[1]）。
func TestWieldSkillSlotIsOneBased(t *testing.T) {
	full618, ok1 := fs2server.SummonSkillFullIDAt("618", 1)
	full638, ok2 := fs2server.SummonSkillFullIDAt("638", 1)
	if !ok1 || !ok2 {
		t.Skip("配置里没有 base 618/638")
	}

	// 1) 拖到孔位 1（缘生）→ Skills[0]
	f := newSummonFixture(t)
	s := &f.st.Summons[0]
	s.SkillLib, s.Skills = []string{"618", "638"}, nil
	f.call(t, 464, []interface{}{int32(1), int32(1), "618", int32(1)})
	if len(s.Skills) != 1 || s.Skills[0] != full618 {
		t.Fatalf("拖到孔位 1 应落 Skills[0]=%q，实得 %v（旧实现会错到 Skills[1]）", full618, s.Skills)
	}

	// 2) 拖到孔位 3 → Skills[2]，中间空栏位保留（栏位号不能被压缩）
	// 孔位 3 需境界 ≥2（客户端 pos_to_jingjie），所以这只灵兽先升到 25 级。
	f2 := newSummonFixture(t)
	s2 := &f2.st.Summons[0]
	s2.Grade, s2.Jingjie = 25, 2
	s2.SkillLib, s2.Skills = []string{"618", "638"}, nil
	f2.call(t, 464, []interface{}{int32(1), int32(1), "638", int32(3)})
	if len(s2.Skills) != 3 || s2.Skills[0] != "" || s2.Skills[1] != "" || s2.Skills[2] == "" {
		t.Fatalf("拖到孔位 3 应落 Skills[2]、前两格空，实得 %v", s2.Skills)
	}

	// 3) 拖到已占用的孔位 1 → 覆盖该格（客户端此处已弹「替换」确认）
	f3 := newSummonFixture(t)
	s3 := &f3.st.Summons[0]
	s3.SkillLib, s3.Skills = []string{"618", "638"}, nil
	f3.call(t, 464, []interface{}{int32(1), int32(1), "618", int32(1)})
	f3.call(t, 464, []interface{}{int32(1), int32(1), "638", int32(1)})
	if len(s3.Skills) != 1 || s3.Skills[0] != full638 {
		t.Fatalf("同一孔位再拖另一技能应覆盖，实得 %v", s3.Skills)
	}

	// 4) 重复装备判定也用换算后的下标：同一技能拖回自己所在孔位不应报错
	f3.call(t, 464, []interface{}{int32(1), int32(1), "638", int32(1)})
	if len(s3.Skills) != 1 || s3.Skills[0] != full638 {
		t.Fatalf("同一技能拖回原位应幂等，实得 %v", s3.Skills)
	}

	// 5) slot=0（替换按钮/465）→ 自动选第一个空位
	f4 := newSummonFixture(t)
	s4 := &f4.st.Summons[0]
	s4.SkillLib, s4.Skills = []string{"618", "638"}, []string{"", "", full618}
	f4.call(t, 464, []interface{}{int32(1), int32(1), "638", int32(0)})
	if len(s4.Skills) != 3 || s4.Skills[0] != full638 || s4.Skills[2] != full618 {
		t.Fatalf("slot=0 应填第一个空位，实得 %v", s4.Skills)
	}
}

// 断言 7：464 装备路径的匹配前提——SkillLib 存 base，客户端传的 base_id 直接命中。
// 464 的注册闭包没有独立入口函数，这里锁它依赖的两步：
// indexOfSkillBase 命中 + 之后按境界取完整 id。二者成立即保证写入 Skills 的是完整 id。
func TestEquipPathMatchesBaseAgainstFullIDLib(t *testing.T) {
	lib := []string{"39", "618", "645"} // SkillLib 的正确形态：base
	cases := []struct {
		base, want string
	}{
		{"39", "39"},   // 地裂：客户端传 base，精确命中
		{"618", "618"}, // 保佑：同上
		{"9999", ""},   // 库里没有 → 未学会，应拒绝
		// 客户端永远传 skill_info.base_id（面板自己砍位得到的），所以
		// 「库里 base + 传入完整 id」不是正常链路。故意**不做双向匹配**：
		// 库里 1 位 base "1"（养生）会把传入的 base "10"（水润）误命中，
		// 宁可不命中走「未学会」拒掉，也不能装错技能。
		{"6451", ""},
	}
	for _, c := range cases {
		idx := indexOfSkillBase(lib, c.base)
		if c.want == "" {
			if idx >= 0 {
				t.Errorf("base %q 不应命中，实得 idx=%d", c.base, idx)
			}
			continue
		}
		if idx < 0 || lib[idx] != c.want {
			t.Errorf("base %q 应定位到 %q，实得 idx=%d 值=%q", c.base, c.want, idx, safeAt(lib, idx))
			continue
		}
		// 命中后 464 会再按境界取档写完整 id（见断言 6 的端到端覆盖）。
		if full, ok := fs2server.SummonSkillFullIDAt(lib[idx], fs2server.SummonJingjieByGrade(10)); ok {
			if full == lib[idx] && len(lib[idx]) < 2 {
				t.Errorf("库内值不合法：%q", lib[idx])
			}
		}
	}
}

// 断言 9：464 取消激活（action=0）必须按 base 归一匹配。
//
// 回归场景（2026-12-08 用户报告「无法取消激活技能」）：当时卸下分支是
// `v == name` 精确相等，而客户端 unactive_skill 发的是 base_id "618"、
// Skills 存的是完整 id "6183" → 永远匹配不上，取消静默失败。
func TestUnactivePathMatchesBaseAgainstFullIDSlots(t *testing.T) {
	f618 := wantFull(t, "618")
	f39 := wantFull(t, "39")

	// 1) 先走装备路径（传 base → 写入完整 id），再走卸下路径。
	slots := []string{f618, f39, ""}
	if got := clearSkillSlotsByBase(slots, "618"); got != 1 {
		t.Fatalf("按 base 取消应清空 1 个栏位，实得 %d（slots=%v）", got, slots)
	}
	if slots[0] != "" || slots[1] != f39 {
		t.Fatalf("只应清掉 618 那格，实得 %v", slots)
	}

	// 2) 旧形态残留（Skills 里直接存 base）也要能取消。
	if got := clearSkillSlotsByBase([]string{"618"}, "618"); got != 1 {
		t.Errorf("等值 base 应命中，实得 %d", got)
	}

	// 3) 空栏位不能被当成命中（否则重复取消会虚报成功）。
	if got := clearSkillSlotsByBase([]string{"", ""}, "618"); got != 0 {
		t.Errorf("空栏位不应命中，实得 %d", got)
	}
	if got := clearSkillSlotsByBase([]string{"6183"}, ""); got != 0 {
		t.Errorf("空 baseID 不应命中，实得 %d", got)
	}

	// 4) 不能误伤同前缀的更长 id（"111" 不应清掉 "1110101"）。
	if got := clearSkillSlotsByBase([]string{"1110101"}, "111"); got != 0 {
		t.Errorf("裸前缀误伤：base 111 不应清掉 1110101，实得 %d", got)
	}

	// 5) 同一 base 的多档同时存在时全部清掉（不留尾巴）。
	if got := clearSkillSlotsByBase([]string{"6183", "6185", "391"}, "618"); got != 2 {
		t.Errorf("同 base 多档应全部清空，实得 %d", got)
	}
}

func safeAt(list []string, i int) string {
	if i < 0 || i >= len(list) {
		return "<无>"
	}
	return list[i]
}
