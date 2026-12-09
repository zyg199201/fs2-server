package fs2server

import "testing"

// TestEquipCollectBonus 用临时注入的套装配置验证收集加成口径：
// 集齐整套给 reward_v/2；未集齐不给；reward_v2 大于阈值时再给 reward_v2/2。
func TestEquipCollectBonus(t *testing.T) {
	st := newEquipTestState()
	const key = "GEA1101"
	cfg, ok := NewEquipConfigByKey(key)
	if !ok {
		t.Fatalf("装备配置 %s 不存在", key)
	}
	const setID int32 = 99001
	equipSetCfgByID[setID] = &EquipSetConfig{
		SetID:          setID,
		ServerRewardK:  "iAttack",
		RewardV:        100,
		ServerRewardK2: "iHpMax",
		RewardV2:       60,
	}
	equipSetKeys[setID] = []string{key}
	defer func() {
		delete(equipSetCfgByID, setID)
		delete(equipSetKeys, setID)
	}()

	st.EquipCollected[setID] = map[int32]bool{cfg.PlaceIndex: true}
	bonus := EquipCollectBonus(st)
	if bonus["iAttack"] != 50 {
		t.Fatalf("主属性=%d want 50", bonus["iAttack"])
	}
	if bonus["iHpMax"] != 30 {
		t.Fatalf("副属性=%d want 30", bonus["iHpMax"])
	}

	delete(st.EquipCollected[setID], cfg.PlaceIndex)
	if got := EquipCollectBonus(st); len(got) != 0 {
		t.Fatalf("未集齐仍给加成: %v", got)
	}

	// 旧套装表里的 iAtt 别名应能落到 iAttack。
	const aliasSet int32 = 99002
	equipSetCfgByID[aliasSet] = &EquipSetConfig{SetID: aliasSet, ServerRewardK: "iAtt", RewardV: 50}
	equipSetKeys[aliasSet] = []string{key}
	defer func() {
		delete(equipSetCfgByID, aliasSet)
		delete(equipSetKeys, aliasSet)
	}()
	st.EquipCollected[aliasSet] = map[int32]bool{cfg.PlaceIndex: true}
	if got := EquipCollectBonus(st)["iAttack"]; got != 25 {
		t.Fatalf("别名奖励=%d want 25", got)
	}

	// 新版套装 100001：未集齐 12 个部位不给，集齐后按 newSets 配置给。
	delete(st.EquipCollected, aliasSet)
	st.EquipCollected[100001] = map[int32]bool{cfg.PlaceIndex: true}
	if got := EquipCollectBonus(st); len(got) != 0 {
		t.Fatalf("新版套装未集齐不应有加成: %v", got)
	}
	slots := map[int32]bool{}
	for i := int32(1); i <= 12; i++ {
		slots[i] = true
	}
	st.EquipCollected[100001] = slots
	if got := EquipCollectBonus(st)["iAttack"]; got != 25 {
		t.Fatalf("新版套装集齐奖励=%d want 25", got)
	}
}
