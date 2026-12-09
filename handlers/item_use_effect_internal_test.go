package handlers

// item_use_effect_internal_test.go —— 装备宝盒候选池断言。
//
// 规则命中只是第一步：池子为空时玩家会收到「该宝盒暂无可获得的装备」，
// 一样是"用不了"。这里锁住精良宝盒族在 6 个门派 × 各自境界档下都能抽到货。

import (
	"testing"

	"fs2server"
)

func TestEquipBoxPoolNonEmptyForGemBoxes(t *testing.T) {
	cases := []struct {
		cType  string
		tier   int
		expect string // 期望池前缀里的品质字母
	}{
		{"ZH00591", 2, "B"}, // 30级 → 旋照
		{"ZH00592", 3, "B"}, // 50级 → 筑基
		{"ZH00593", 4, "B"}, // 70级 → 开光
		{"ZH00594", 4, "B"},
		{"ZH00595", 4, "B"},
		{"ZH00596", 5, "B"}, // 100级 → 灵虚
		{"ZH00597", 5, "B"},
	}
	for _, c := range cases {
		rule, ok := fs2server.RuleForItem(c.cType)
		if !ok {
			t.Errorf("%s 无规则，跳过池检查", c.cType)
			continue
		}
		if rule.Quality != c.expect || rule.Tier != c.tier {
			t.Errorf("%s 规则口径不符：quality=%q tier=%d（期望 %s/%d）",
				c.cType, rule.Quality, rule.Tier, c.expect, c.tier)
			continue
		}
		// 6 个门派都要能开出货（门派字母 A..F）。
		for school := 1; school <= 6; school++ {
			st := &fs2server.PlayerState{School: int32(school)}
			pool := equipBoxPool(st, rule)
			if len(pool) == 0 {
				t.Errorf("%s 门派=%d tier=%d 候选池为空（玩家会看到「暂无可获得的装备」）",
					c.cType, school, c.tier)
				continue
			}
			// 品质前缀校验：key 前 4 位 = 品质+E+门派字母+境界。
			want := c.expect + "E" + string(rune('A'+school-1)) + string(rune('0'+c.tier))
			for _, key := range pool {
				if len(key) < 4 || key[:4] != want {
					t.Errorf("%s 门派=%d 池内含前缀不符的 key=%q（期望前 4 位 %q）",
						c.cType, school, key, want)
					break
				}
			}
		}
	}
}

// TestEquipBoxPoolLegacyFallback 缘生档（tier=1）B 品质无货时回退 G 品质，不返回空池。
func TestEquipBoxPoolLegacyFallback(t *testing.T) {
	rule, ok := fs2server.RuleForItem("ZH00136") // 缘生精良装备宝盒
	if !ok {
		t.Fatal("ZH00136 无规则")
	}
	st := &fs2server.PlayerState{School: 1}
	if pool := equipBoxPool(st, rule); len(pool) == 0 {
		t.Error("缘生档应回退 G 品质，不应为空")
	}
}

// TestEquipBoxEffectEndToEnd 端到端：100008 背上那 2 个 ZH00591 真能开出装备。
// 用临时 PlayersDir，不碰真实存档。
func TestEquipBoxEffectEndToEnd(t *testing.T) {
	cfg := loadSummonCfg(t)
	rule, ok := fs2server.RuleForItem("ZH00591")
	if !ok {
		t.Fatal("ZH00591 仍无规则")
	}
	st := &fs2server.PlayerState{
		UID: 1, Name: "t", School: 2, Items: map[string]uint32{"ZH00591": 2},
		ItemInst: map[string]uint32{"ZH00591": 9001},
	}
	st.Normalize()
	st.Items["ZH00591"] = 2 // Normalize 可能清掉无堆叠项，重新压入
	st.BagStacks = append(st.BagStacks, fs2server.BagStack{
		InstID: 9001, CType: "ZH00591", Amount: 2, Slot: 1,
	})
	a := &fs2server.PlayerActor{
		UID: st.UID, State: st, PlayersDir: t.TempDir(),
		In: make(chan fs2server.Msg, 8), Out: make(chan []byte, 64),
	}
	beforeEquip := len(st.EquipInstances)
	// 玩家右键的就是这格（inst=9001）：prefer 语义下应优先扣这一堆。
	equipBoxEffect(a, cfg, rule, "ZH00591", int32(9001))
	if got := st.Items["ZH00591"]; got != 1 {
		t.Errorf("开盒后盒子应剩 1，实得 %d", got)
	}
	// 新装备进背包（背包堆或装备实例任一增长即算发放成功）。
	// 新装备落在 EquipInstances（实例表），不是普通堆叠。
	if len(st.EquipInstances) == beforeEquip {
		t.Errorf("开盒未产生装备实例：EquipInstances=%d（开盒前 %d）", len(st.EquipInstances), beforeEquip)
	}
}
