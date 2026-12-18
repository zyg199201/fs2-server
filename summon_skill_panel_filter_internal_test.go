package fs2server

// summon_skill_panel_filter_internal_test.go —— 灵兽 67 技能面板过滤口径
// （2026-12-13 修正：只剔纯被动 + 纯触发技，无 CD 无耗蓝的主动技必须保留）。
//
// 旧实现复用人物技能的 filterCastableSkillIDs，「CD==0 且无耗蓝 ⇒ 触发技」
// 这条启发式把 8015 反馈 / 8035 断后 / 7945 嫁祸 等真主动技一起藏掉，
// 真机上表现为「灵兽有技能但战斗技能栏里点不到」。

import (
	"reflect"
	"testing"
)

// 无 CD 无耗蓝的真主动技：一条都不能少（这些技能本回合就能放）。
func TestFilterSummonSkillIDsKeepsUncostedActives(t *testing.T) {
	cases := []uint32{
		8015, // 反馈：物理伤害 + 主人护盾
		8035, // 断后：为友方隐身
		8025, // 百川归海：水伤 + 护盾
		7945, // 嫁祸：驱散主人负面 + 水伤
		7935, // 报恩：耗血复活队友
		7855, // 自焚：耗血群体治疗
		7715, // 护主：给主人挡伤
		9601, // 生死劫：trigger + damage 混合技（可施放部分必须留）
	}
	got := filterSummonSkillIDs(cases)
	want := []uint32{7715, 7855, 7935, 7945, 8015, 8025, 8035, 9601} // 输出按 id 升序
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("无 CD 无耗蓝的主动技被过滤：got=%v want=%v", got, want)
	}
}

// 纯被动与纯触发技不进技能栏（被动走 registerSummonPassives，触发技自动生效）。
func TestFilterSummonSkillIDsDropsPassiveAndPureTrigger(t *testing.T) {
	got := filterSummonSkillIDs([]uint32{
		3305, // 反震：passive（受击时反射）
		6183, // 保佑：passive（入场时给队友免死）
		8005, // 高级减速：trigger 命中时减速，纯触发
		8015, // 反馈：主动，必须保留
	})
	want := []uint32{8015}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("被动/纯触发技应被剔除：got=%v want=%v", got, want)
	}
}

// 同组（去末位）只留最高级，与人物技能栏同口径。
func TestFilterSummonSkillIDsKeepsHighestPerGroup(t *testing.T) {
	got := filterSummonSkillIDs([]uint32{8011, 8013, 8015, 8012})
	want := []uint32{8015}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("同组应只留最高级：got=%v want=%v", got, want)
	}
}

// 换宠/召唤重发 67 必须与开战同口径：非数字与空串跳过，被动/纯触发技剔除。
func TestSummonSkillIDListMatchesPanelFilter(t *testing.T) {
	su := NewSummonInstance(91, 11011)
	su.Skills = []string{"3305", "8015", "8005", "", "abc", "0"}
	if got := summonSkillIDList(&su); got != "8015" {
		t.Fatalf("换宠 67 技能列口径不符：got=%q want=%q", got, "8015")
	}
	if got := summonSkillIDList(nil); got != "" {
		t.Fatalf("nil 灵兽应返回空串，实得 %q", got)
	}
}
