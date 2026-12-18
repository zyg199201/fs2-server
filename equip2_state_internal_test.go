package fs2server

import (
	"fmt"
	"fs2server/internal/config"
	equipcfg "fs2server/internal/equip"
	"testing"
)

func newEquipTestState() *PlayerState {
	st := &PlayerState{UID: 1001, School: 1, Level: 60}
	st.Normalize()
	return st
}

func TestEquipRulesLoad(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	r := equipcfg.EquipRulesTable()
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
	r := &equipcfg.EquipRules{
		Version:      1,
		EquipVersion: 2,
		Groups:       equipcfg.EquipGroupRules{StartID: 501, BuiltinCount: 3, DefaultCurrent: 501, MaxCustom: 10, NamePrefix: "方案"},
		Bag:          equipcfg.EquipBagRules{FirstBag: 1, BagCount: 4, SlotPerBag: 36},
		Messages: map[string]string{
			"bagFull": "x", "notInBag": "x", "wrongSchool": "x",
			"levelTooLow": "x", "invalidGroup": "x", "notWorn": "x",
		},
		AttrFields: map[string]string{},
	}
	if err := r.Validate(); err == nil {
		t.Fatal("attrFields 为空时应报错")
	}
}

func TestNewEquipConfigQuery(t *testing.T) {
	cfg, ok := equipcfg.NewEquipConfigByKey("GEA1101")
	if !ok {
		t.Fatal("GEA1101 未找到")
	}
	if cfg.SetID != 100001 || cfg.PlaceIndex != 1 || cfg.Durability <= 0 {
		t.Fatalf("GEA1101 配置异常: %+v", cfg)
	}
	if cfg.Name == "" {
		t.Fatal("GEA1101 名称为空")
	}
	keys := equipcfg.EquipKeysBySet(100001)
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
		UID:    100003,
		School: 5,
		Level:  126,
		BagState: BagState{
			Items:      map[string]uint32{"BEE2402": 1, "BEE3409": 2},
			ItemInst:   map[string]uint32{"BEE2402": 7, "BEE3409": 8},
			NextItemID: 5,
		},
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
		UID:    100004,
		School: 5,
		Level:  126,
		BagState: BagState{
			Items:    map[string]uint32{"BEE2402": 0},
			ItemInst: map[string]uint32{"BEE2402": 9},
		},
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
	attackID, ok := config.PropNameToID("iAttack")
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
	cfg, _ := equipcfg.NewEquipConfigByKey("GEA1101")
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	if got := equipcfg.EquipRulesTable().Departments["5"]; len(got) != 3 || got[1] != "仁佑" {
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	equipcfg.EnsureNewEquipConfigs()
	rules := equipcfg.EquipRulesTable()
	seen := map[int32]map[string]bool{}
	for key, cfg := range equipcfg.AllNewEquipConfigs() {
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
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

// 收集点亮必须精确到等级档：收 70 级件不能把 30 级同部位一起点亮。
func TestMarkEquipCollectedByLevel(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	st := newEquipTestState()
	// BED2101 = 100002/重明/部位1/lv30；BED4101 = 同套同系同部位/lv70。
	if _, ok := GrantEquipInstance(st, "BED4101"); !ok {
		t.Fatal("发放 BED4101 失败")
	}
	lv70 := equipcfg.EquipCollectedLevelKey(100002, equipcfg.CollectLevelIndex(70))
	lv30 := equipcfg.EquipCollectedLevelKey(100002, equipcfg.CollectLevelIndex(30))
	if got := st.EquipCollectedByLevel[lv70]["重明"][1]; !got {
		t.Fatalf("70 级重明武器应点亮，实际 %+v", st.EquipCollectedByLevel[lv70])
	}
	if got := st.EquipCollectedByLevel[lv30]["重明"][1]; got {
		t.Fatal("收 70 级件不应点亮 30 级同部位")
	}
	if got := st.EquipCollectedByLevel[lv70]["雷翼"]; got != nil && len(got) > 0 {
		t.Fatalf("重明件不应点亮雷翼，实际 %+v", got)
	}
	// 不同套系同档同部位互不影响
	p70 := equipcfg.EquipCollectedLevelKey(100003, equipcfg.CollectLevelIndex(70))
	if got := st.EquipCollectedByLevel[p70]["重明"][1]; got {
		t.Fatal("100002 的件不应点亮 100003 同档同部位")
	}
}

// 虚拟 setid 编解码必须一一对应。
func TestCollectSetIDRoundTrip(t *testing.T) {
	id := equipcfg.CollectSetID(100001, "天命")
	setID, dept, lidx, virtual := equipcfg.ParseCollectSetID(id)
	if !virtual || setID != 100001 || dept != "天命" || lidx != 0 {
		t.Fatalf("解析失败: id=%d -> set=%d dept=%s lidx=%d virtual=%v", id, setID, dept, lidx, virtual)
	}
	if got := equipcfg.CollectSetID(100001, ""); got != 100001 {
		t.Fatalf("空门派应返回真实 setid，实际 %d", got)
	}
	if setID, _, _, virtual := equipcfg.ParseCollectSetID(100001); virtual || setID != 100001 {
		t.Fatalf("真实 setid 不应被识别成虚拟 id: set=%d virtual=%v", setID, virtual)
	}
}

// 带等级档的虚拟 setid：编解码一一对应，且不与旧编码撞号。
func TestCollectLevelSetIDRoundTrip(t *testing.T) {
	for _, lv := range equipcfg.CollectLevels {
		id := equipcfg.CollectLevelSetID(100003, "重明", lv)
		if id < equipcfg.CollectLevelSetIDBase || id >= equipcfg.CollectSetIDBase {
			t.Fatalf("等级档虚拟 id 越界: lv=%d id=%d", lv, id)
		}
		setID, dept, lidx, virtual := equipcfg.ParseCollectSetID(id)
		if !virtual || setID != 100003 || dept != "重明" || lidx != equipcfg.CollectLevelIndex(lv) {
			t.Fatalf("解析失败: lv=%d id=%d -> set=%d dept=%s lidx=%d virtual=%v",
				lv, id, setID, dept, lidx, virtual)
		}
	}
	// 旧编码仍要能解析（168 个组合不重叠）
	for _, dept := range equipcfg.CollectDepartments {
		oldID := equipcfg.CollectSetID(100002, dept)
		if _, d, lidx, v := equipcfg.ParseCollectSetID(oldID); !v || d != dept || lidx != 0 {
			t.Fatalf("旧编码解析失败: dept=%s id=%d", dept, oldID)
		}
	}
	if got := equipcfg.CollectLevelSetID(100003, "重明", 45); got != 100003 {
		t.Fatalf("非整档应退回真实 setid，实际 %d", got)
	}
}
