package fs2server

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

// persist_internal_test.go —— 存档往返与旧档兼容守卫。

// TestPersistRoundTrip 构造含全部物品/养成容器的 PlayerState，msgpack 往返后一致。
func TestPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	slot := NewFazhenSlot(1)
	slot.Props[1] = 12
	st := &PlayerState{
		UID:  91001,
		Name: "往返测试",
		Cash: 12345,
		BagState: BagState{
			Items: map[string]uint32{
				"ZH00137": 3,
				"YP01003": 1,
			},
			ItemInst:   map[string]uint32{"ZH00137": 7},
			NextItemID: 7,
			GemItems:   map[uint32]string{1: "BS12011"},
			GemAttrs:   map[uint32]GemAttr{1: {AttrID: "wubaoji", Quality: 100}},
		},
		EquipState: EquipState{
			EquipInstances: map[uint32]EquipInst{
				2: {ID: 2, Holes: []string{"BS17010"}},
			},
			EquipGemAttrs: map[uint32]map[int32]GemAttr{2: {1: {AttrID: "attack", Quality: 100}}},
		},
		FabaoState: FabaoState{
			FabaoList: []FabaoInstance{{
				FabaoID: 1,
				TypeID:  101,
				Pos:     1,
				Name:    "降魔杵",
				Jingjie: 3,
				Fazhen:  []FazhenSlot{slot},
				Props:   map[int32]int32{1: 12},
			}},
			FightFabaoID:  1,
			FabaoGiftDone: true,
		},
		FlyState: FlyState{
			FlyTools: []FlyTool{
				{Type: "FX00001", Time: 1700000000},
				{Type: "FX00002", Time: 1700000001},
			},
			CurFlyTool:  "FX00002",
			FlyGiftDone: true,
		},
	}
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatalf("保存存档: %v", err)
	}
	got, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatalf("读回存档: %v", err)
	}

	if !reflect.DeepEqual(got.Items, st.Items) {
		t.Errorf("Items=%v want=%v", got.Items, st.Items)
	}
	if !reflect.DeepEqual(got.GemItems, st.GemItems) {
		t.Errorf("GemItems=%v want=%v", got.GemItems, st.GemItems)
	}
	if !reflect.DeepEqual(got.GemAttrs, st.GemAttrs) {
		t.Errorf("GemAttrs=%v want=%v", got.GemAttrs, st.GemAttrs)
	}
	if !reflect.DeepEqual(got.EquipGemAttrs, st.EquipGemAttrs) {
		t.Errorf("EquipGemAttrs=%v want=%v", got.EquipGemAttrs, st.EquipGemAttrs)
	}
	if !reflect.DeepEqual(got.FabaoList, st.FabaoList) {
		t.Errorf("FabaoList=%+v want=%+v", got.FabaoList, st.FabaoList)
	}
	if !reflect.DeepEqual(got.FlyTools, st.FlyTools) {
		t.Errorf("FlyTools=%+v want=%+v", got.FlyTools, st.FlyTools)
	}
	if got.CurFlyTool != st.CurFlyTool || !got.FlyGiftDone || !got.FabaoGiftDone {
		t.Errorf("飞行/发放标记未保留: %+v", got)
	}
}

// TestOldSaveCompat 旧档（无 FlyTools/FlyGiftDone/FabaoGiftDone）可加载并 Normalize。
func TestOldSaveCompat(t *testing.T) {
	dir := t.TempDir()
	old := map[string]interface{}{"UID": uint32(91002), "Name": "老档"}
	b, err := msgpack.Marshal(old)
	if err != nil {
		t.Fatalf("构造旧档: %v", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "91002.msgpack"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := LoadPlayer(dir, 91002)
	if err != nil {
		t.Fatalf("旧档加载: %v", err)
	}
	if st.FlyTools != nil {
		t.Fatalf("旧档 FlyTools 应为 nil，实得 %+v", st.FlyTools)
	}
	st.Normalize()
	if st.FlyTools == nil || len(st.FlyTools) != 0 {
		t.Fatalf("Normalize 后 FlyTools 应为空切片，实得 %+v", st.FlyTools)
	}
	if st.FlyGiftDone || st.FabaoGiftDone {
		t.Fatal("旧档发放标记应为 false")
	}
}
