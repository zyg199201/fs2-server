package fs2server

// xk_round4_fidelity_test.go —— 2026-12-14 第四轮「按客户端权威实现」守卫：
// 覆盖用户拍板/要求修复的七个点，防止回退成旧口径。
//
//	①逆境 112030/112040：drain 必须有命中闸（desc 明写命中率，旧实现 100% 落蓝）
//	  且 drain/debuff 共用同一公式（方案 A 同生共死，靠 env.HitRoll 缓存）；
//	②碎镜 1610401：req 由原版脏值 42 回到组内等级惯例 1；
//	③六棱飞霜 142030：爆裂伤害覆盖中心 + 周围 3*3（9），不再 count=4 截断；
//	④凝血箭 143090：desc「施放5级百步穿杨」→ damage + random_state(66% 火箭/毒箭) + purge；
//	⑤灵公显圣 112110：己方范围（fanwei2）而非全阵营 all；
//	⑥宿敌 113080：气血上限提升的同时要按数值回血（heal_on_apply）；
//	⑦玄火针 163050：on_death 复活延迟到下回合开始（defer_next_turn）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

func TestRound4DataFidelity(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}

	// ①逆境 / 黑云压境：drain 与 debuff 都带 hit_chance_formula，且公式按目标抗风
	rate := "100-#k(iKangfeng)/#k(iQiangfeng)*100+#k(iFashuChuantou)^0.67/(20+#k(iGrade)*1.5)*100"
	for _, gid := range []string{"112030", "112040"} {
		grp := data.ByGroup[gid]
		if grp == nil {
			t.Fatalf("缺 by_group.%s", gid)
		}
		drain := xk142Def(t, grp, "drain", "")
		if drain == nil {
			t.Fatalf("%s 缺 drain 声明", gid)
		}
		if got, _ := effString(drain.Params, "hit_chance_formula"); got != rate {
			t.Errorf("%s drain 命中公式应为按目标实际抗风的 %q，实得 %q", gid, rate, got)
		}
		deb := xk142Def(t, grp, "debuff", "逆境")
		if deb == nil {
			t.Fatalf("%s 缺 debuff 逆境 声明", gid)
		}
		if got, _ := effString(deb.Params, "hit_chance_formula"); got != rate {
			t.Errorf("%s debuff 逆境命中公式应与 drain 完全一致（方案 A 同生共死），实得 %q", gid, got)
		}
	}

	// ②碎镜：req 不再沿用原版占位 42
	if s := data.ByID["1610401"]; s == nil {
		t.Fatal("缺 by_id.1610401")
	} else if s.Req != 1 {
		t.Errorf("碎镜 1610401 req 应为组内 L1 惯例 1，实得 %d（42 是原版四字段同值的占位脏值）", s.Req)
	} else if s.Scope != "0" {
		t.Errorf("碎镜 1610401 scope 应为 \"0\"（42 不在 fanweiOffsets 内），实得 %q", s.Scope)
	}

	// ③六棱飞霜：爆裂伤害 = 中心 + 周围 3*3
	grp142 := data.ByGroup["142030"]
	if dmg := xk142Def(t, grp142, "damage", ""); dmg == nil {
		t.Fatal("142030 缺 damage 声明")
	} else if mapOf(dmg.Params["target"]) == nil {
		t.Error("142030 damage 必须自带 target（否则回退到组级 count=4 截断）")
	} else {
		tg := mapOf(dmg.Params["target"])
		if v, _ := effInt(tg, "w"); v != 3 {
			t.Errorf("142030 damage target.w 应为 3，实得 %d", v)
		}
		if v, _ := effInt(tg, "h"); v != 3 {
			t.Errorf("142030 damage target.h 应为 3，实得 %d", v)
		}
		if v, _ := effInt(tg, "count"); v != 9 {
			t.Errorf("142030 damage target.count 应为 9（3*3 含中心），实得 %d", v)
		}
	}

	// ④凝血箭：三段结构 + 按级取"凝血箭等级+1 的百步穿杨"公式
	grp143 := data.ByGroup["143090"]
	if grp143 == nil {
		t.Fatal("缺 by_group.143090")
	}
	if dmg := xk142Def(t, grp143, "damage", ""); dmg == nil {
		t.Fatal("143090 缺 damage 声明")
	} else if _, isStr := dmg.Params["formula"].(string); isStr {
		t.Error("143090 damage 公式必须是索引（字符串常量会锁死等级，无法按「凝血箭等级+1」取百步穿杨）")
	}
	rs := xk142Def(t, grp143, "random_state", "")
	if rs == nil {
		t.Fatal("143090 缺 random_state（desc「施放5级百步穿杨」含 66% 火箭/毒箭）")
	}
	if v, _ := effFloat(rs.Params, "hit_chance"); v != 66 {
		t.Errorf("143090 random_state 命中率应为 66，实得 %v", v)
	}
	if st, ok := rs.Params["states"].([]any); !ok || len(st) != 2 {
		t.Errorf("143090 random_state 应声明火箭/毒箭两支，实得 %v", rs.Params["states"])
	}
	if xk142Def(t, grp143, "dot", "毒箭") != nil {
		t.Error("143090 不应再有固定 dot 毒箭（旧实现丢了 火箭分支）")
	}
	// 用户口径 2026-12-14：凝血箭释放的百步穿杨等级 = 凝血箭等级 + 1
	// （凝血箭 L3 → 百步穿杨 L4 = +2182；L4 → L5 = +3273）。
	for sid, want := range map[string]string{
		"1430901": "#k(iAttack)+340",  // L1 → 百步穿杨 L2
		"1430902": "#k(iAttack)+982",  // L2 → L3
		"1430903": "#k(iAttack)+2182", // L3 → L4
		"1430904": "#k(iAttack)+3273", // L4 → L5
	} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id.%s", sid)
		}
		resolved, err := skillpkg.ResolveEffectFormulas(data.EffectDefsOf(sid), info.Formulas)
		if err != nil {
			t.Fatalf("%s 效果公式解析失败: %v", sid, err)
		}
		got, _ := effString(resolved[0].Params, "formula")
		if got != want {
			t.Errorf("%s 伤害公式应为「凝血箭等级+1」的百步穿杨 %q，实得 %q", sid, want, got)
		}
	}

	// ⑤灵公显圣：己方范围（fanwei2），不是全阵营
	grp112 := data.ByGroup["112110"]
	if tg := grp112.Target; tg == nil {
		t.Fatal("112110 缺组级 target")
	} else if sel, _ := tg["selector"].(string); sel != "area" {
		t.Errorf("112110 target.selector 应为 area（desc「己方范围目标」），实得 %q", sel)
	} else if fw, _ := tg["fanwei"].(string); fw != "fanwei2" {
		t.Errorf("112110 target.fanwei 应为 fanwei2（客户端 range），实得 %q", fw)
	}

	// ⑥宿敌：上限提升要同时补血
	grp113 := data.ByGroup["113080"]
	buff := xk142Def(t, grp113, "buff", "宿敌")
	if buff == nil {
		t.Fatal("113080 缺 buff 宿敌")
	}
	if !effBool(buff.Params, "heal_on_apply") {
		t.Error("113080 desc「气血上限和气血提高」→ buff 必须 heal_on_apply（旧实现只加上限不回血）")
	}

	// ⑦玄火针：延迟复活
	grp163 := data.ByGroup["163050"]
	buff163 := xk142Def(t, grp163, "buff", "玄火针")
	if buff163 == nil {
		t.Fatal("163050 缺 buff 玄火针")
	}
	raw, ok := buff163.Params["on_death"].([]any)
	if !ok || len(raw) == 0 {
		t.Fatal("163050 缺 on_death 复活声明")
	}
	rev := mapOf(raw[0])
	if rev == nil || !effBool(rev, "defer_next_turn") {
		t.Error("163050 on_death.revive 必须 defer_next_turn（desc「下回合开始时复活」）")
	}
	for _, sid := range []string{"1630501", "1630502", "1630503", "1630504", "1630505"} {
		s := data.ByID[sid]
		if s == nil || len(s.EffectDefs) == 0 {
			continue
		}
		sub := mapOf(s.EffectDefs[0].Params["on_death"])
		_ = sub
		list, _ := s.EffectDefs[0].Params["on_death"].([]any)
		if len(list) > 0 {
			if m := mapOf(list[0]); m == nil || !effBool(m, "defer_next_turn") {
				t.Errorf("%s on_death.revive 也必须 defer_next_turn（引擎按 by_id 读 defs 的路径）", sid)
			}
		}
	}
}
