package fs2server

// skill_attr_guard_test.go —— 技能数据属性键全量守卫（属性加成审计第五轮 A-15）。
//
// 背景：A-5「祭剑」曾把 by_id.effects_detail（审计镜像，生产代码零读取方）
// 改成 iWuliBaoji 而运行时读的 by_group.effect_defs 仍是死键 iPhysicalCrit，
// 测试全绿但真机无效。根因是没有任何守卫能同时覆盖两份数据。
//
// 本文件补两条全量守卫：
//   ① 每个 effect_defs/effects_detail 的 attr 必须在服务端有消费方（或显式白名单）；
//   ② by_group.*.effect_defs 与同组 by_id.*.effect_defs 必须逐条同 type/attr/state
//      （把 xk_131_test.go 只覆盖 4 个组的比对推广到全表）。

import (
	skillpkg "fs2server/internal/skill"
	"os"
	"strings"
	"testing"
)

// attrConsumerWhitelist 显式放行的属性键：服务端没有 AttrOf 读取方，但属于
// 已知设计（不是「数据写了没人读」的死键）。新增条目必须写明理由。
var attrConsumerWhitelist = map[string]string{
	"speed": "by_id.1320801 等 debuff 用裸名 speed（无 i 前缀），属既有数据写法",
}

// attrConsumerKeys 服务端确实读取的属性键全集（AttrOf / attrs map 写入点）。
// 与 fightflow.go summonAttrs / enemyAttrs / CharAttributes 的键集合同源；
// 新增消费方时同步补这里，否则守卫会误报。
var attrConsumerKeys = map[string]bool{
	"iAttack": true, "iDefence": true, "iSpeed": true, "iAgile": true,
	"iHpMax": true, "iMpMax": true, "iHp": true, "iMp": true,
	"iGrade": true, "iJingjie": true,
	"iQiangdi": true, "iQiangshui": true, "iQiangfeng": true, "iQianghuo": true,
	"iKangdi": true, "iKangshui": true, "iKangfeng": true, "iKanghuo": true,
	"iFashuChuantou": true, "iFashuKangxing": true, "iFashu": true,
	"iWuliBaojiji": true, "iWuliBaoji": true, "iWuliBaojidu": true,
	"iFashuBaoji": true, "iFashuBaojidu": true,
	"iKangWuliBaoji": true, "iKangFashuBaoji": true,
	"iWuliPofang": true, "iWuliMianyi": true,
	"iQuankang": true, "iHealInPct": true,
	"iMingzhong": true, // 敌方快照写入；玩家侧暂无消费方（A-3 待产品口径）
}

// effectAttrKeys 抽取一条效果声明里的 attr（单键或数组）。
func effectAttrKeys(def skillpkg.EffectDef) []string {
	var out []string
	switch av := def.Params["attr"].(type) {
	case string:
		if av != "" {
			out = append(out, av)
		}
	case []any:
		for _, x := range av {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// TestSkillEffectAttrsHaveConsumers 全量守卫①：技能数据里出现的每个 attr
// 必须在服务端有消费方（或在 attrConsumerWhitelist 里显式放行）。
// 这条守卫能一次性挡住「数据写了服务端不认识的属性名」这类静默失败。
func TestSkillEffectAttrsHaveConsumers(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	check := func(sec, id string, defs []skillpkg.EffectDef) {
		for i, def := range defs {
			for _, attr := range effectAttrKeys(def) {
				if attrConsumerKeys[attr] {
					continue
				}
				if _, ok := attrConsumerWhitelist[attr]; ok {
					continue
				}
				t.Errorf("%s.%s effect_defs[%d] type=%s attr=%q 无服务端消费方且不在白名单（死键）",
					sec, id, i, def.Type, attr)
			}
		}
	}
	for id, g := range data.ByGroup {
		check("by_group", id, g.EffectDefs)
	}
	for id, g := range data.ByID {
		check("by_id", id, g.EffectDefs)
	}
}

// TestGroupAndIDEffectDefsAligned 全量守卫②：同组 by_group.effect_defs 与
// by_id.effect_defs 必须逐条同 type/attr/state。任一份被单独修改都会在这里暴露。
func TestGroupAndIDEffectDefsAligned(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	sig := func(defs []skillpkg.EffectDef) []string {
		out := make([]string, 0, len(defs))
		for _, d := range defs {
			attrs := strings.Join(effectAttrKeys(d), "|")
			state, _ := d.Params["state"].(string)
			out = append(out, d.Type+"/"+attrs+"/"+state)
		}
		return out
	}
	for gid, g := range data.ByGroup {
		if len(g.EffectDefs) == 0 {
			continue
		}
		want := sig(g.EffectDefs)
		for id, s := range data.ByID {
			if !strings.HasPrefix(id, gid) || len(id) != len(gid)+1 {
				continue
			}
			if len(s.EffectDefs) == 0 {
				continue
			}
			got := sig(s.EffectDefs)
			if len(got) != len(want) {
				t.Errorf("组 %s / 技能 %s：effect_defs 条数不一致（组=%d 条=%d）",
					gid, id, len(want), len(got))
				continue
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("组 %s / 技能 %s：effect_defs[%d] 漂移\n  组级=%s\n  条目=%s",
						gid, id, i, want[i], got[i])
				}
			}
		}
	}
}

// TestNoPhysicalCritDeadKey 专项回归：iPhysicalCrit 曾是祭剑写错的死键
// （全仓零消费方），修好后不得再出现在任何效果声明里。
func TestNoPhysicalCritDeadKey(t *testing.T) {
	raw, err := os.ReadFile("internal/assets/embed/data/skills_data.json")
	if err != nil {
		t.Fatalf("读 skills_data.json: %v", err)
	}
	if strings.Contains(string(raw), "iPhysicalCrit") {
		t.Error("skills_data.json 仍含死键 iPhysicalCrit（critLevel 只读 iWuliBaojiji/iWuliBaoji）")
	}
}
