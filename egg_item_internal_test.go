package fs2server

// egg_item_internal_test.go —— 灵兽蛋配置识别与候选生成。

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// TestEggItemConfig 精良/珍稀灵兽蛋的品质档识别。
func TestEggItemConfig(t *testing.T) {
	if g, ok := EggItem("ZH00436"); !ok || g != 2 {
		t.Fatalf("精良灵兽蛋 grow=%d ok=%v want 2", g, ok)
	}
	if g, ok := EggItem("ZH00437"); !ok || g != 3 {
		t.Fatalf("珍稀灵兽蛋 grow=%d ok=%v want 3", g, ok)
	}
	if _, ok := EggItem("ZH00118"); ok {
		t.Fatal("非蛋物品不应识别为蛋")
	}
}

// TestEggRollsQuality 候选数量与品质必须与蛋一致。
func TestEggRollsQuality(t *testing.T) {
	rolls := EggRolls("ZH00436", 6)
	if len(rolls) != 6 {
		t.Fatalf("候选数=%d want 6", len(rolls))
	}
	for i, r := range rolls {
		if r.TypeID == 0 || r.Grow != 2 {
			t.Fatalf("候选 %d 非法：%+v", i, r)
		}
		if summonpkg.SummonProp(r.TypeID).Rarity != 2 {
			t.Fatalf("候选 %d 品质档不符：typeid=%d rarity=%d", i, r.TypeID, summonpkg.SummonProp(r.TypeID).Rarity)
		}
	}
}
