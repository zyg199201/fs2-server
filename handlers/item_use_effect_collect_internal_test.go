package handlers

import (
	equipcfg "fs2server/internal/equip"
	"testing"

	"fs2server"
)

// TestEquipPieceCollectedByLevel 复现 2026-12-13 用户现场并升到等级档口径：
// 100002 并集 12 部位已被跨派系收满、甚至同派系 30 级档也收满了，
// 但「重明 50 级档」只收过 7、11，此时 50 级精良宝盒（BED3*）的重明件
// 必须判为未收集，否则整盒仍会被误拒。
func TestEquipPieceCollectedByLevel(t *testing.T) {
	st := &fs2server.PlayerState{}
	st.Normalize()

	// 并集：12 部位全满（模拟跨派系收满）
	all := map[int32]bool{}
	for p := int32(1); p <= 12; p++ {
		all[p] = true
	}
	st.EquipCollected[100002] = all
	// 派系版：重明只收 7、11
	st.EquipCollectedByDept[100002] = map[string]map[int32]bool{
		"重明": {7: true, 11: true},
	}
	// 等级档版：只有 30 级档收满，50 级档只收 7、11
	st.EquipCollectedByLevel[equipcfg.EquipCollectedLevelKey(100002, equipcfg.CollectLevelIndex(30))] =
		map[string]map[int32]bool{"重明": all}
	st.EquipCollectedByLevel[equipcfg.EquipCollectedLevelKey(100002, equipcfg.CollectLevelIndex(50))] =
		map[string]map[int32]bool{"重明": {7: true, 11: true}}

	keys := equipcfg.NewEquipItemKeysByPrefix("BED3")
	if len(keys) == 0 {
		t.Fatal("BED3 池为空，前缀口径变了？")
	}

	unowned, chongmingUnowned := 0, 0
	for _, k := range keys {
		cfg, ok := equipcfg.NewEquipConfigByKey(k)
		if !ok {
			continue
		}
		if !equipPieceCollected(st, k) {
			unowned++
			if cfg.Department == "重明" {
				chongmingUnowned++
			}
		}
	}
	if unowned == 0 {
		t.Fatal("并集满时仍判全部已收集，修复未生效")
	}
	if chongmingUnowned != 10 {
		t.Fatalf("50 级档重明应剩 10 个部位可收（12-2），实得 %d", chongmingUnowned)
	}

	// 收满的 30 级档不应再出件
	for _, k := range equipcfg.NewEquipItemKeysByPrefix("BED2") {
		cfg, ok := equipcfg.NewEquipConfigByKey(k)
		if !ok || cfg.Department != "重明" {
			continue
		}
		if !equipPieceCollected(st, k) {
			t.Fatalf("30 级档重明已收满，%s 部位 %d 不应再判未收集", k, cfg.PlaceIndex)
		}
	}
}
