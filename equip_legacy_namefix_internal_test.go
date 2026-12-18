package fs2server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var nameFixBatch = []string{
	"PE44706", "PE44707", "PE44708", "PE44709", "PE44710", "PE44711",
	"PE44712", "PE44713", "PE44714", "PE44715", "PE44716", "PE44717",
}

// TestLegacyAuditSpecifiedKeysAligned 12 件治理后应无冲突（config=item=prior）。
func TestLegacyAuditSpecifiedKeysAligned(t *testing.T) {
	cs := AuditSpecifiedKeys(nameFixBatch, false)
	if len(cs) != 0 {
		t.Fatalf("12 件治理后应无冲突，实得 %d：%+v", len(cs), cs)
	}
}

// TestLegacyAuditAllStable 全量审计仍应有冲突（其余未治理 key），且结果稳定排序。
func TestLegacyAuditAllStable(t *testing.T) {
	a := AuditSpecifiedKeys(nil, true)
	if len(a) == 0 {
		t.Fatal("全量审计应仍存在未治理的冲突 key")
	}
	b := AuditSpecifiedKeys(nil, true)
	if len(a) != len(b) {
		t.Fatalf("两次全量审计数量不一致：%d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Key != b[i].Key {
			t.Fatalf("审计结果非稳定排序：%d %s vs %s", i, a[i].Key, b[i].Key)
		}
	}
}

// TestLegacyRenameIdempotent 定向改名：仅目标 key 变化、幂等、非目标不动。
func TestLegacyRenameIdempotent(t *testing.T) {
	dir := t.TempDir()
	itemPath := filepath.Join(dir, "info_equip_item.lua.dec")
	priorPath := filepath.Join(dir, "info_strengthen_prior_s4.lua.dec")
	itemSrc := "\n\tPE44706 = {\n\t\tname = TEXT(\"撼天\"),\n\t},\n\tPE44718 = {\n\t\tname = TEXT(\"不该动\"),\n\t},\n"
	priorSrc := "\n\tPE44706 = {\n\t\tequip_name = TEXT(\"撼天\"),\n\t},\n"
	if err := os.WriteFile(itemPath, []byte(itemSrc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(priorPath, []byte(priorSrc), 0644); err != nil {
		t.Fatal(err)
	}

	renameSpecifiedKeysInDir(dir, []string{"PE44706"})
	got, _ := os.ReadFile(itemPath)
	if !strings.Contains(string(got), `name = TEXT("广法弓")`) {
		t.Fatalf("目标 key 未改名：%s", got)
	}
	if !strings.Contains(string(got), `name = TEXT("不该动")`) {
		t.Fatalf("非目标 key 被误改：%s", got)
	}
	pgot, _ := os.ReadFile(priorPath)
	if !strings.Contains(string(pgot), `equip_name = TEXT("广法弓")`) {
		t.Fatalf("prior 未改名：%s", pgot)
	}

	// 幂等：再跑一次内容不变。
	renameSpecifiedKeysInDir(dir, []string{"PE44706"})
	got2, _ := os.ReadFile(itemPath)
	pgot2, _ := os.ReadFile(priorPath)
	if string(got) != string(got2) || string(pgot) != string(pgot2) {
		t.Fatal("改名非幂等（第二次运行内容变化）")
	}
}

// TestLegacyPropExParsed 验证 PE44706 的 prop_ex_k/v 解析。
func TestLegacyPropExParsed(t *testing.T) {
	cfg, ok := LegacyEquipConfigByKey("PE44706")
	if !ok {
		t.Fatal("PE44706 配置缺失")
	}
	if len(cfg.PropEx) != 5 {
		t.Fatalf("PropEx 数量=%d want 5: %+v", len(cfg.PropEx), cfg.PropEx)
	}
	wantK := []string{"攻击", "物理暴击等级", "攻击", "攻击", "破防等级"}
	wantV := []float64{258.15, 65.72, 258.15, 258.15, 33.79}
	for i := range cfg.PropEx {
		if cfg.PropEx[i].K != wantK[i] {
			t.Fatalf("第 %d 条 K=%q want %q", i+1, cfg.PropEx[i].K, wantK[i])
		}
		if d := cfg.PropEx[i].V - wantV[i]; d > 0.5 || d < -0.5 {
			t.Fatalf("第 %d 条 V=%.3f want≈%.2f", i+1, cfg.PropEx[i].V, wantV[i])
		}
	}
}

// TestLegacyStrengthenAttrFormula 验证 round(prop_ex_v×c/5) 聚合（攻击三条叠加）。
func TestLegacyStrengthenAttrFormula(t *testing.T) {
	st := &PlayerState{UID: 1, School: 4, Level: 64}
	st.Normalize()
	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok || len(ids) != 1 {
		t.Fatal("发放失败")
	}
	id := ids[0]
	inst, _ := st.LegacyEquipInstanceByID(id)

	// c=0 → 无贡献
	st.EquipStrengthen["PE44706"] = 0
	if m := legacyEquipStrengthenAttr(inst, st); m != nil {
		t.Fatalf("c=0 应无贡献: %v", m)
	}

	// c=2 → iAttack=3×round(258.15*2/5)=3×103=309; 暴击=26; 破防=14
	st.EquipStrengthen["PE44706"] = 2
	m := legacyEquipStrengthenAttr(inst, st)
	if m["iAttack"] != 309 || m["iWuliBaojiji"] != 26 || m["iWuliPofang"] != 14 {
		t.Fatalf("c=2 贡献异常: %v", m)
	}

	// c=5 → iAttack=3×258=774; 暴击=66; 破防=34
	st.EquipStrengthen["PE44706"] = 5
	m = legacyEquipStrengthenAttr(inst, st)
	if m["iAttack"] != 774 || m["iWuliBaojiji"] != 66 || m["iWuliPofang"] != 34 {
		t.Fatalf("c=5 贡献异常: %v", m)
	}

	// c=8 clamp 到 5，应与 c=5 相同
	st.EquipStrengthen["PE44706"] = 8
	if m8 := legacyEquipStrengthenAttr(inst, st); m8["iAttack"] != 774 {
		t.Fatalf("c>5 未 clamp 到 5: %v", m8)
	}

	// 集成：穿戴后 EquipAttrBonus 应 = 基础 + 附加（c=2 时 iAttack=1012+309=1321）
	st.EquipStrengthen["PE44706"] = 2
	if _, _, reason := st.LegacyWieldEquip(id, st.EquipCurrentGroup); reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}
	bonus := EquipAttrBonus(st)
	if bonus["iAttack"] != 1321 {
		t.Fatalf("EquipAttrBonus iAttack=%d want 1321 (base1012+prop309)", bonus["iAttack"])
	}
}
