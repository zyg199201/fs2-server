package fs2server

import (
	"strings"
	"testing"
)

func TestGemAttrPoolsAndTips(t *testing.T) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		t.Fatal("成长规则表未加载")
	}
	// 每个颜色前缀都必须有池，且池内 AttrID 都能产生属性文本。
	for prefix := range rules.Gem.Types {
		pool := rules.Gem.AttrPools[prefix]
		if len(pool) == 0 {
			t.Fatalf("颜色 %s 属性池为空", prefix)
		}
		cType := prefix + "010"
		attr := GemAttr{AttrID: pool[0], Quality: 100}
		tips := GemAttrTips(cType, attr)
		if tips == "" || !strings.Contains(tips, " ") {
			t.Fatalf("%s 属性文本为空: attr=%+v", cType, attr)
		}
	}
	// 一级红钻石（BS11）攻击或强法，数值 = 1 × 20。
	attr, ok := RandomGemAttr("BS11010")
	if !ok {
		t.Fatal("BS11010 应能随机属性")
	}
	tips := GemAttrTips("BS11010", attr)
	if attr.AttrID == "attack" && (!strings.Contains(tips, "攻击 +20") || !strings.Contains(tips, "极品度 100%")) {
		t.Fatalf("攻击文本=%q want 攻击 +20（极品度 100%%）", tips)
	}
	if attr.AttrID == "qiangfa" && (!strings.Contains(tips, "强法 +20") || !strings.Contains(tips, "极品度 100%")) {
		t.Fatalf("强法文本=%q want 强法 +20（极品度 100%%）", tips)
	}
	if _, ok := RandomGemAttr("BS01010"); ok {
		t.Fatal("矿石不应有实例属性")
	}
}

func TestNormalizeGemAttrsDeterministic(t *testing.T) {
	st := &PlayerState{
		BagState: BagState{GemItems: map[uint32]string{7: "BS12011"}},
		EquipState: EquipState{EquipInstances: map[uint32]EquipInst{
			3: {ID: 3, Type: "BEE2402", Holes: []string{"BS17010", ""}},
		}},
	}
	st.Normalize()
	first, ok := st.GemAttrs[7]
	if !ok || first.AttrID == "" {
		t.Fatalf("宝石属性未补齐: %+v", st.GemAttrs)
	}
	holeAttr, ok := st.EquipGemAttrs[3][1]
	if !ok || holeAttr.AttrID == "" {
		t.Fatalf("孔位属性未补齐: %+v", st.EquipGemAttrs)
	}
	// 清空后再次归一，稳定种子应得到同一属性。
	delete(st.GemAttrs, 7)
	delete(st.EquipGemAttrs[3], 1)
	st.Normalize()
	if st.GemAttrs[7] != first {
		t.Fatalf("重复归一属性变化: %+v -> %+v", first, st.GemAttrs[7])
	}
	if st.EquipGemAttrs[3][1] != holeAttr {
		t.Fatalf("重复归一孔位属性变化: %+v -> %+v", holeAttr, st.EquipGemAttrs[3][1])
	}
	// 清空空孔记录。
	if _, ok := st.EquipGemAttrs[3][2]; ok {
		t.Fatal("空孔不应有属性")
	}
}

func TestEquipGemSlotCountAndColor(t *testing.T) {
	cases := map[string]int32{"GEA1101": 0, "BEE2402": 1, "PEA2101": 2, "OEA1101": 2}
	for key, want := range cases {
		if got := EquipGemSlotCount(key); got != want {
			t.Fatalf("EquipGemSlotCount(%s)=%d want %d", key, got, want)
		}
	}
	if !EquipIsSuit("BT13101") {
		t.Fatal("BT13101 应在套装表")
	}
	if got := EquipGemSlotCount("BT13101"); got != 2 {
		t.Fatalf("套装 B 孔数=%d want 2", got)
	}
	// BEE2402 部位 2 孔 1 为黄色(6)：红色不行，多彩可以。
	if GemColorAllowed("BS11010", 2, 1) {
		t.Fatal("红宝石不应镶入黄色孔")
	}
	if !GemColorAllowed("BS17010", 2, 1) {
		t.Fatal("多彩宝石应可镶入任意孔")
	}
}

func TestGemQualityAffectsValue(t *testing.T) {
	_, full, _, ok := GemAttrValue("BS11011", GemAttr{AttrID: "attack", Quality: 100})
	if !ok || full != 20 {
		t.Fatalf("满品质攻击=%d/%v want 20/true", full, ok)
	}
	_, half, _, ok := GemAttrValue("BS11011", GemAttr{AttrID: "attack", Quality: 50})
	if !ok || half != 10 {
		t.Fatalf("50%% 品质攻击=%d/%v want 10/true", half, ok)
	}
	tips := GemAttrTips("BS11011", GemAttr{AttrID: "attack", Quality: 50})
	if !strings.Contains(tips, "极品度 50%") {
		t.Fatalf("半品质 tips 应含极品度: %q", tips)
	}
	if detail := GemAttrDetail("BS11011", GemAttr{AttrID: "attack", Quality: 100}); !strings.Contains(detail, "极品度 100%") {
		t.Fatalf("详情应始终含极品度: %q", detail)
	}
	// 低等级 + 低极品度不能算成 0 导致文本为空。
	_, low, _, ok := GemAttrValue("BS17011", GemAttr{AttrID: "chuangtou", Quality: 1})
	if !ok || low != 1 {
		t.Fatalf("1%% 品质穿透=%d/%v want 1/true", low, ok)
	}
	if detail := GemAttrDetail("BS17011", GemAttr{AttrID: "chuangtou", Quality: 1}); detail == "" {
		t.Fatal("低品质属性详情不应为空")
	}
	if detail := GemAttrDetail("BS11011", GemAttr{AttrID: "slow", Quality: 1}); detail == "" {
		t.Fatal("负向属性详情不应为空")
	}
	// 数值驱动：47/60 应反算为 78%，而不是先定百分比再乘。
	_, v, _, ok := GemAttrValue("BS11030", GemAttr{AttrID: "attack", Value: 47})
	if !ok || v != 47 {
		t.Fatalf("数值驱动属性=%d/%v want 47/true", v, ok)
	}
	detail := GemAttrDetail("BS11030", GemAttr{AttrID: "attack", Value: 47})
	if !strings.Contains(detail, "极品度 78%") {
		t.Fatalf("47/60 应显示 78%%: %q", detail)
	}
	fullDetail := GemAttrDetail("BS11030", GemAttr{AttrID: "attack", Value: 60})
	if !strings.Contains(fullDetail, "极品度 100%") {
		t.Fatalf("满值应显示 100%%: %q", fullDetail)
	}
}

func TestGemAttrTipsGoldAtFullQuality(t *testing.T) {
	tips := GemAttrTips("BS11011", GemAttr{AttrID: "attack", Quality: 100})
	if !strings.Contains(tips, "#cFFD700") || !strings.Contains(tips, "极品度 100%") {
		t.Fatalf("100%% 背包 tips 应为金色: %q", tips)
	}
	normal := GemAttrTips("BS11011", GemAttr{AttrID: "attack", Quality: 77})
	if strings.Contains(normal, "#cFFD700") || !strings.Contains(normal, "极品度 77%") {
		t.Fatalf("非 100%% 背包 tips 不应金色: %q", normal)
	}
}

func TestGemQualityColorTiers(t *testing.T) {
	cases := map[int32]string{10: "FFFFFF", 25: "FFFFFF", 26: "66CCFF", 50: "66CCFF", 51: "33CC66", 75: "33CC66", 76: "BF5FFF", 99: "BF5FFF", 100: "FFD700"}
	for q, want := range cases {
		if got := GemQualityColor(q); got != want {
			t.Fatalf("GemQualityColor(%d)=%s want %s", q, got, want)
		}
	}
}

func TestNormalizeRepairsGemAttr(t *testing.T) {
	st := &PlayerState{
		BagState: BagState{
			GemItems: map[uint32]string{9: "BS11010"},
			GemAttrs: map[uint32]GemAttr{9: {AttrID: "不存在的属性", Quality: 0}},
		},
	}
	st.Normalize()
	got := st.GemAttrs[9]
	if got.AttrID == "不存在的属性" || got.AttrID == "" {
		t.Fatalf("非法属性应被修复: %+v", got)
	}
	if got.Quality <= 0 {
		t.Fatalf("零品质应被修复: %+v", got)
	}
}

func TestGemEmbedLevelAndCash(t *testing.T) {
	if got := GemEmbedLevel("BS11011"); got != 0 {
		t.Fatalf("一级宝石门槛=%d want 0", got)
	}
	if got := GemEmbedLevel("BS11071"); got != 100 {
		t.Fatalf("七级宝石门槛=%d want 100", got)
	}
	if got := GemEmbedCash("BS11070"); got != 490 {
		t.Fatalf("七级宝石镶嵌费用=%d want 490", got)
	}
	if got := GemBindType("BS11011"); got != "BS11010" {
		t.Fatalf("绑定 cType=%s want BS11010", got)
	}
	if !GemTradeable("BS11011") || GemTradeable("BS11010") {
		t.Fatal("cType 末位交易标记解析错误")
	}
}
