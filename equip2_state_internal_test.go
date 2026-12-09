package fs2server

import (
	"fmt"
	"testing"
)

func newEquipTestState() *PlayerState {
	st := &PlayerState{UID: 1001, School: 1, Level: 60}
	st.Normalize()
	return st
}

func TestEquipRulesLoad(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	r := EquipRulesTable()
	if r == nil {
		t.Fatal("规则表为空")
	}
	if r.EquipVersion != 2 {
		t.Fatalf("equipVersion=%d want 2", r.EquipVersion)
	}
	if r.Groups.StartID != 501 {
		t.Fatalf("startId=%d want 501", r.Groups.StartID)
	}
	if _, ok := r.AttrFields["attack"]; !ok {
		t.Fatal("attrFields 缺 attack")
	}
}

func TestEquipRulesValidateMissingField(t *testing.T) {
	r := &EquipRules{
		Version:      1,
		EquipVersion: 2,
		Groups:       EquipGroupRules{StartID: 501, BuiltinCount: 3, DefaultCurrent: 501, MaxCustom: 10, NamePrefix: "方案"},
		Bag:          EquipBagRules{FirstBag: 1, BagCount: 4, SlotPerBag: 36},
		Messages: map[string]string{
			"bagFull": "x", "notInBag": "x", "wrongSchool": "x",
			"levelTooLow": "x", "invalidGroup": "x", "notWorn": "x",
		},
		AttrFields: map[string]string{},
	}
	if err := r.validate(); err == nil {
		t.Fatal("attrFields 为空时应报错")
	}
}

func TestNewEquipConfigQuery(t *testing.T) {
	cfg, ok := NewEquipConfigByKey("GEA1101")
	if !ok {
		t.Fatal("GEA1101 未找到")
	}
	if cfg.SetID != 100001 || cfg.PlaceIndex != 1 || cfg.Durability <= 0 {
		t.Fatalf("GEA1101 配置异常: %+v", cfg)
	}
	if cfg.Name == "" {
		t.Fatal("GEA1101 名称为空")
	}
	keys := EquipKeysBySet(100001)
	if len(keys) == 0 {
		t.Fatal("套装 100001 装备列表为空")
	}
	if keys[0] != "GEA1101" {
		t.Fatalf("套装首件=%s want GEA1101", keys[0])
	}
}

func TestWearUnwearAndCollect(t *testing.T) {
	st := newEquipTestState()
	if st.EquipCurrentGroup != 501 {
		t.Fatalf("默认组=%d want 501", st.EquipCurrentGroup)
	}
	inst, ok := GrantEquipInstance(st, "GEA1101")
	if !ok {
		t.Fatal("发放 GEA1101 失败")
	}
	if inst.Bag <= 0 || inst.Pos <= 0 {
		t.Fatalf("发放后未进背包: %+v", inst)
	}

	replaced, reason := st.WearEquip(inst.ID, 501)
	if reason != "" || len(replaced) != 0 {
		t.Fatalf("首次穿戴失败 reason=%q replaced=%v", reason, replaced)
	}
	worn, _ := st.EquipInstanceByID(inst.ID)
	if worn.Bag != 0 || worn.Pos != 0 {
		t.Fatalf("穿戴后仍在背包: %+v", worn)
	}
	if !st.EquipGroups[501][inst.ID] {
		t.Fatal("组内缺少实例")
	}
	if !st.EquipCollected[100001][1] {
		t.Fatal("收集未点亮 100001/1")
	}

	// 同部位第二件：替换旧的，旧件回背包。
	inst2, ok := GrantEquipInstance(st, "GEA1101")
	if !ok {
		t.Fatal("发放第二件失败")
	}
	replaced, reason = st.WearEquip(inst2.ID, 501)
	if reason != "" {
		t.Fatalf("替换穿戴失败: %s", reason)
	}
	if len(replaced) != 1 || replaced[0] != inst.ID {
		t.Fatalf("replaced=%v want [%d]", replaced, inst.ID)
	}
	old, _ := st.EquipInstanceByID(inst.ID)
	if old.Bag <= 0 {
		t.Fatalf("被替换装备未回背包: %+v", old)
	}

	// 卸下：回背包，组内清空。
	if reason := st.UnwieldEquip(inst2.ID, 501); reason != "" {
		t.Fatalf("卸下失败: %s", reason)
	}
	if len(st.EquipGroups[501]) != 0 {
		t.Fatal("卸下后组内仍有装备")
	}
	back, _ := st.EquipInstanceByID(inst2.ID)
	if back.Bag <= 0 {
		t.Fatalf("卸下后未回背包: %+v", back)
	}
}

func TestWearRestriction(t *testing.T) {
	st := newEquipTestState()
	st.Level = 1
	inst, ok := GrantEquipInstance(st, "GEA1101")
	if !ok {
		t.Fatal("发放失败")
	}
	st.School = 2
	if _, reason := st.WearEquip(inst.ID, 501); reason != "wrongSchool" {
		t.Fatalf("门派限制未生效: reason=%q", reason)
	}
}

func TestEquipGroupIsolation(t *testing.T) {
	st := newEquipTestState()
	inst, _ := GrantEquipInstance(st, "GEA1101")
	if _, reason := st.WearEquip(inst.ID, 502); reason != "" {
		t.Fatalf("穿戴到 502 失败: %s", reason)
	}
	if st.EquipGroups[501][inst.ID] {
		t.Fatal("实例不应出现在 501")
	}
	if !st.EquipGroups[502][inst.ID] {
		t.Fatal("实例应出现在 502")
	}
	// 另一组同部位装备互不影响。
	inst2, _ := GrantEquipInstance(st, "GEA1101")
	if _, reason := st.WearEquip(inst2.ID, 501); reason != "" {
		t.Fatalf("穿戴到 501 失败: %s", reason)
	}
	if len(st.EquipGroups[502]) != 1 || len(st.EquipGroups[501]) != 1 {
		t.Fatal("跨组穿戴互相影响")
	}
}

func TestEquipBagSlotAvoidsItems(t *testing.T) {
	st := newEquipTestState()
	st.Items["ZH00137"] = 1
	st.ItemInst["ZH00137"] = 5
	st.NextItemID = 5
	st.NormalizeBag() // 普通物品占 1 号格
	inst, ok := GrantEquipInstance(st, "GEA1101")
	if !ok {
		t.Fatal("发放失败")
	}
	if inst.Bag != 1 || inst.Pos != 2 {
		t.Fatalf("装备栏位=%d/%d want 1/2", inst.Bag, inst.Pos)
	}
}

func TestMigrateNewEquipItems(t *testing.T) {
	st := &PlayerState{
		UID:        100003,
		School:     5,
		Level:      126,
		Items:      map[string]uint32{"BEE2402": 1, "BEE3409": 2},
		ItemInst:   map[string]uint32{"BEE2402": 7, "BEE3409": 8},
		NextItemID: 5,
	}
	st.Normalize()

	if _, ok := st.Items["BEE2402"]; ok {
		t.Fatal("迁移后 Items 仍含 BEE2402")
	}
	if _, ok := st.Items["BEE3409"]; ok {
		t.Fatal("迁移后 Items 仍含 BEE3409")
	}
	if _, ok := st.ItemInst["BEE2402"]; ok {
		t.Fatal("迁移后 ItemInst 仍含 BEE2402")
	}
	if len(st.EquipInstances) != 3 {
		t.Fatalf("实例数=%d want 3", len(st.EquipInstances))
	}
	seen := map[uint32]bool{}
	byType := map[string]int{}
	for id, inst := range st.EquipInstances {
		if id <= 5 {
			t.Fatalf("实例 id=%d 未超过 NextItemID=5", id)
		}
		if seen[id] {
			t.Fatalf("实例 id=%d 重复", id)
		}
		seen[id] = true
		if inst.Bag <= 0 || inst.Pos <= 0 {
			t.Fatalf("实例 %d@%s 未分配背包位: %+v", id, inst.Type, inst)
		}
		if inst.Last <= 0 {
			t.Fatalf("实例 %d@%s 耐久未初始化: %+v", id, inst.Type, inst)
		}
		byType[inst.Type]++
	}
	if byType["BEE2402"] != 1 || byType["BEE3409"] != 2 {
		t.Fatalf("按 key 实例数=%v want BEE2402:1 BEE3409:2", byType)
	}
	if st.NextEquipID != st.NextItemID {
		t.Fatalf("NextEquipID=%d NextItemID=%d 未同步", st.NextEquipID, st.NextItemID)
	}

	// 幂等：再次 Normalize 不新增实例。
	st.Normalize()
	if len(st.EquipInstances) != 3 {
		t.Fatalf("二次 Normalize 后实例数=%d want 3", len(st.EquipInstances))
	}
}

func TestMigrateNewEquipItemsZeroCount(t *testing.T) {
	st := &PlayerState{
		UID:      100004,
		School:   5,
		Level:    126,
		Items:    map[string]uint32{"BEE2402": 0},
		ItemInst: map[string]uint32{"BEE2402": 9},
	}
	st.Normalize()
	if _, ok := st.Items["BEE2402"]; ok {
		t.Fatal("零数量记录应被删除")
	}
	if _, ok := st.ItemInst["BEE2402"]; ok {
		t.Fatal("零数量实例映射应被删除")
	}
	if len(st.EquipInstances) != 0 {
		t.Fatalf("零数量不应生成实例: %v", st.EquipInstances)
	}
}

func TestEquipAttrMerge(t *testing.T) {
	st := newEquipTestState()
	if st.Attrs == nil {
		st.Attrs = map[string]uint64{}
	}
	before := CharAttributes(st)
	attackID, ok := PropNameToID("iAttack")
	if !ok {
		t.Fatal("iAttack 未找到")
	}
	var beforeAttack int32
	for _, kv := range before {
		if kv[0] == attackID {
			beforeAttack = kv[1]
		}
	}

	inst, _ := GrantEquipInstance(st, "GEA1101")
	if _, reason := st.WearEquip(inst.ID, 501); reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}
	cfg, _ := NewEquipConfigByKey("GEA1101")
	after := CharAttributes(st)
	var afterAttack int32
	for _, kv := range after {
		if kv[0] == attackID {
			afterAttack = kv[1]
		}
	}
	if afterAttack-beforeAttack != int32(cfg.BaseAttrs["attack"]) {
		t.Fatalf("攻击加成=%d want %d", afterAttack-beforeAttack, cfg.BaseAttrs["attack"])
	}
}

// 穿戴按装备系别归组：玉虚宫玩家在 501（风火）下穿仁佑武器，应落到 502。
func TestWearEquipAutoRoutesByDepartment(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	if got := EquipRulesTable().Departments["5"]; len(got) != 3 || got[1] != "仁佑" {
		t.Fatalf("departments[5]=%v，与客户端 DEPART_LIST 不一致", got)
	}
	st := &PlayerState{UID: 2001, School: 5, Level: 60}
	st.Normalize()
	inst := EquipInst{ID: 1, Type: "GEE1401", Bag: 1, Pos: 1, Last: 120, Holes: []string{}}
	st.EquipInstances[1] = inst
	if st.NextEquipID < 1 {
		st.NextEquipID = 1
	}
	replaced, used, reason := st.WearEquipAuto(1, 501)
	if reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}
	if len(replaced) != 0 {
		t.Fatalf("不应替换装备: %v", replaced)
	}
	if used != 502 {
		t.Fatalf("仁佑装备应进入 502，实际 %d", used)
	}
	if st.EquipGroups[501][1] {
		t.Fatal("仁佑装备不应留在 501（风火）")
	}
	if !st.EquipGroups[502][1] {
		t.Fatal("仁佑装备应进入 502（仁佑）")
	}
}

// 登录归位：501 里历史穿错的仁佑装备应迁到 502，且幂等。
func TestReconcileEquipDepartments(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	st := &PlayerState{UID: 2002, School: 5, Level: 60}
	st.Normalize()
	inst := EquipInst{ID: 2, Type: "GEE1401", Last: 120, Holes: []string{}}
	st.EquipInstances[2] = inst
	st.EquipGroups[501][2] = true
	if !st.ReconcileEquipDepartments() {
		t.Fatal("存在穿错系别的装备时应返回 changed=true")
	}
	if st.EquipGroups[501][2] {
		t.Fatal("仁佑装备不应留在 501")
	}
	if !st.EquipGroups[502][2] {
		t.Fatal("仁佑装备应归位到 502")
	}
	if st.ReconcileEquipDepartments() {
		t.Fatal("归位后再次执行应为幂等（changed=false）")
	}
}

// 全门派覆盖：所有新装备配置的 department 都必须能归入本门派对应系别组。
func TestAllSchoolEquipDepartmentsRoutable(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	if newEquipCfgByKey == nil {
		loadNewEquipConfigs()
	}
	rules := EquipRulesTable()
	seen := map[int32]map[string]bool{}
	for key, cfg := range newEquipCfgByKey {
		if cfg == nil || cfg.SchoolLimit < 1 || cfg.SchoolLimit > 6 || cfg.Department == "" {
			continue
		}
		st := &PlayerState{School: cfg.SchoolLimit}
		gid, ok := st.EquipGroupForDepartment(cfg.Department)
		if !ok {
			t.Fatalf("门派%d 系别%s 的装备 %s 无法归组", cfg.SchoolLimit, cfg.Department, key)
		}
		list := rules.Departments[fmt.Sprintf("%d", cfg.SchoolLimit)]
		want := int32(0)
		for i, dep := range list {
			if dep == cfg.Department {
				want = rules.Groups.StartID + int32(i)
				break
			}
		}
		if want == 0 {
			t.Fatalf("规则表 departments[%d] 缺少系别 %s", cfg.SchoolLimit, cfg.Department)
		}
		if gid != want {
			t.Fatalf("装备 %s 门派%d 系别%s 归组 %d，应为 %d", key, cfg.SchoolLimit, cfg.Department, gid, want)
		}
		if seen[cfg.SchoolLimit] == nil {
			seen[cfg.SchoolLimit] = map[string]bool{}
		}
		seen[cfg.SchoolLimit][cfg.Department] = true
	}
	for school := int32(1); school <= 6; school++ {
		for _, dep := range rules.Departments[fmt.Sprintf("%d", school)] {
			if !seen[school][dep] {
				t.Fatalf("门派%d 系别%s 没有任何装备配置", school, dep)
			}
		}
	}
}

// 首次点亮装备集部位应排入 621 通知；同部位重复获得不重复通知。
func TestMarkEquipCollectedQueuesNotice(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	st := newEquipTestState()
	if _, ok := GrantEquipInstance(st, "GEA1101"); !ok {
		t.Fatal("发放 GEA1101 失败")
	}
	if len(st.PendingEquipCollect) != 1 {
		t.Fatalf("首次点亮应排队 1 条通知，实际 %d", len(st.PendingEquipCollect))
	}
	ev := st.PendingEquipCollect[0]
	if ev.SetID != 100001 || ev.Slot != 1 {
		t.Fatalf("通知应为 set=100001 slot=1，实际 %+v", ev)
	}
	if _, ok := GrantEquipInstance(st, "GEA1101"); !ok {
		t.Fatal("再次发放 GEA1101 失败")
	}
	if len(st.PendingEquipCollect) != 1 {
		t.Fatalf("同部位重复获得不应重复排队，实际 %d", len(st.PendingEquipCollect))
	}
}

// 收集点亮要同时写入门派维度，621 通知携带门派。
func TestMarkEquipCollectedByDept(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	st := newEquipTestState()
	if _, ok := GrantEquipInstance(st, "GEE1101"); !ok { // 风火 武器
		t.Fatal("发放 GEE1101 失败")
	}
	if _, ok := GrantEquipInstance(st, "GEE1402"); !ok { // 仁佑 帽子
		t.Fatal("发放 GEE1402 失败")
	}
	if got := st.EquipCollectedByDept[100001]["风火"][1]; !got {
		t.Fatalf("风火武器应记入 100001/风火/1，实际 %+v", st.EquipCollectedByDept[100001])
	}
	if got := st.EquipCollectedByDept[100001]["仁佑"][2]; !got {
		t.Fatalf("仁佑帽子应记入 100001/仁佑/2，实际 %+v", st.EquipCollectedByDept[100001])
	}
	if st.EquipCollectedByDept[100001]["风火"][2] {
		t.Fatal("风火不应记录仁佑部位的收集")
	}
	for _, ev := range st.PendingEquipCollect {
		if ev.Dept == "" {
			t.Fatalf("621 通知应携带门派，实际 %+v", ev)
		}
	}
}

// 虚拟 setid 编解码必须一一对应。
func TestCollectSetIDRoundTrip(t *testing.T) {
	id := CollectSetID(100001, "天命")
	setID, dept, virtual := ParseCollectSetID(id)
	if !virtual || setID != 100001 || dept != "天命" {
		t.Fatalf("解析失败: id=%d -> set=%d dept=%s virtual=%v", id, setID, dept, virtual)
	}
	if got := CollectSetID(100001, ""); got != 100001 {
		t.Fatalf("空门派应返回真实 setid，实际 %d", got)
	}
	if setID, _, virtual := ParseCollectSetID(100001); virtual || setID != 100001 {
		t.Fatalf("真实 setid 不应被识别成虚拟 id: set=%d virtual=%v", setID, virtual)
	}
}
