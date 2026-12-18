package fs2server

import (
	"reflect"
	"testing"

	"fs2server/internal/assets"
	proto "fs2server/internal/protocol"
)

// 老档零值 Normalize：默认灵兽 + 默认法宝，并给出战位一个有效实例。
func TestNormalizeOldStateDefaults(t *testing.T) {
	st := &PlayerState{}
	st.Normalize()

	if len(st.Summons) != 1 {
		t.Fatalf("默认灵兽数量=%d want=1", len(st.Summons))
	}
	got := st.Summons[0]
	if got.SummonID != 1 || got.TypeID != defaultSummonTypeID {
		t.Errorf("默认灵兽 id/typeid=(%d,%d) want=(1,%d)", got.SummonID, got.TypeID, defaultSummonTypeID)
	}
	if st.FightSummonID != 1 {
		t.Errorf("FightSummonID=%d want=1", st.FightSummonID)
	}
	if len(st.FabaoList) != 1 {
		t.Fatalf("默认法宝数量=%d want=1", len(st.FabaoList))
	}
	fa := st.FabaoList[0]
	if fa.FabaoID != 1 || fa.TypeID != defaultFabaoTypeID {
		t.Errorf("默认法宝 id/typeid=(%d,%d) want=(1,%d)", fa.FabaoID, fa.TypeID, defaultFabaoTypeID)
	}
	if st.FightFabaoID != 1 {
		t.Errorf("FightFabaoID=%d want=1", st.FightFabaoID)
	}
	// 默认实例的 map/slice 必须可写，否则后续 handler 赋值会 panic。
	if fa.Props == nil || fa.Fazhen == nil {
		t.Fatalf("默认法宝 Props/Fazhen 未初始化: %#v", fa)
	}
	fa.Props[1] = 10
	if fa.Props[1] != 10 {
		t.Errorf("默认法宝 Props 不可写: %#v", fa.Props)
	}
	if got.Neidans == nil {
		t.Errorf("默认灵兽 Neidans 未初始化: %#v", got)
	}

	// Normalize 在登录/建号/任务里会被重复调用，默认数据不能重复生成。
	st.Normalize()
	if len(st.Summons) != 1 || len(st.FabaoList) != 1 {
		t.Errorf("重复 Normalize 后实例数异常: summons=%d fabaos=%d", len(st.Summons), len(st.FabaoList))
	}
}

// 边界坐标 (0,0) 且 SceneID 非 0 时不能被坐标兜底逻辑重置。
func TestNormalizeKeepsBoundaryPosition(t *testing.T) {
	st := &PlayerState{SceneState: SceneState{SceneID: 1001, PosX: 0, PosY: 0}}
	st.Normalize()
	if st.SceneID != 1001 || st.PosX != 0 || st.PosY != 0 {
		t.Fatalf("边界坐标被重置: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}

	// SceneID==0 仍然是"旧档缺字段"，整组兜底行为保持不变。
	old := &PlayerState{}
	old.Normalize()
	if old.SceneID != 1001 || old.PosX != 100 || old.PosY != 100 {
		t.Fatalf("旧档坐标兜底失败: scene=%d pos=(%d,%d)", old.SceneID, old.PosX, old.PosY)
	}
}

// 旧档 Pets 只读迁移：parsePets 的 typeid 变成 SummonInstance，id 从 1 递增。
func TestNormalizeMigratesPets(t *testing.T) {
	st := &PlayerState{
		SummonState: SummonState{Pets: []map[string]interface{}{
			{"typeid": float64(11011)}, // parsePets 的 JSON 数字形状
			{"typeid": 11012},          // 手工构造 map 的整型形状
		}},
	}
	st.Normalize()

	if len(st.Summons) != 2 {
		t.Fatalf("Pets 迁移后灵兽数=%d want=2", len(st.Summons))
	}
	for i, want := range []uint32{11011, 11012} {
		if got := st.Summons[i].TypeID; got != want {
			t.Errorf("Summons[%d].TypeID=%d want=%d", i, got, want)
		}
		if got := st.Summons[i].SummonID; got != uint32(i+1) {
			t.Errorf("Summons[%d].SummonID=%d want=%d", i, got, i+1)
		}
	}
	if st.FightSummonID != 1 {
		t.Errorf("迁移后默认出战灵兽=%d want=1", st.FightSummonID)
	}
	// Pets 是只读兼容层，迁移不得改动它。
	if len(st.Pets) != 2 {
		t.Errorf("Pets 被改动: %v", st.Pets)
	}
}

// 出战 id 指向不存在的实例时清零；已存在的实例和玩家主动取消出战保持原样。
func TestNormalizeClearsDanglingFightIDs(t *testing.T) {
	st := &PlayerState{
		SummonState: SummonState{
			Summons:       []SummonInstance{{SummonID: 7, TypeID: 11011}},
			FightSummonID: 99,
		},
		FabaoState: FabaoState{
			FabaoList:    []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}},
			FightFabaoID: 98,
		},
	}
	st.Normalize()
	if st.FightSummonID != 0 || st.FightFabaoID != 0 {
		t.Errorf("悬空出战 id 未清零: summon=%d fabao=%d", st.FightSummonID, st.FightFabaoID)
	}
	if len(st.Summons) != 1 || len(st.FabaoList) != 1 {
		t.Fatalf("已有实例被覆盖: summons=%d fabaos=%d", len(st.Summons), len(st.FabaoList))
	}

	valid := &PlayerState{
		SummonState: SummonState{
			Summons:       []SummonInstance{{SummonID: 7, TypeID: 11011}},
			FightSummonID: 7,
		},
		FabaoState: FabaoState{
			FabaoList:    []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}},
			FightFabaoID: 8,
		},
	}
	valid.Normalize()
	if valid.FightSummonID != 7 || valid.FightFabaoID != 8 {
		t.Errorf("有效出战 id 被改动: summon=%d fabao=%d", valid.FightSummonID, valid.FightFabaoID)
	}

	cancelled := &PlayerState{
		SummonState: SummonState{Summons: []SummonInstance{{SummonID: 7, TypeID: 11011}}},
		FabaoState:  FabaoState{FabaoList: []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}}},
	}
	cancelled.Normalize()
	if cancelled.FightSummonID != 0 || cancelled.FightFabaoID != 0 {
		t.Errorf("主动取消出战被重置: summon=%d fabao=%d", cancelled.FightSummonID, cancelled.FightFabaoID)
	}
}

// 非 nil 的空切片是"玩家没有实例"，不属于老档缺字段，不应被注入默认实例；
// 其中的悬空出战 id 仍要清零。
func TestNormalizeKeepsEmptyNonNilInstances(t *testing.T) {
	st := &PlayerState{
		SummonState: SummonState{
			Summons:       []SummonInstance{},
			FightSummonID: 5,
		},
		FabaoState: FabaoState{
			FabaoList:    []FabaoInstance{},
			FightFabaoID: 6,
		},
	}
	st.Normalize()
	if len(st.Summons) != 0 || len(st.FabaoList) != 0 {
		t.Errorf("空切片被注入默认实例: summons=%d fabaos=%d", len(st.Summons), len(st.FabaoList))
	}
	if st.FightSummonID != 0 || st.FightFabaoID != 0 {
		t.Errorf("空列表中的出战 id 未清零: summon=%d fabao=%d", st.FightSummonID, st.FightFabaoID)
	}
}

// petTypeID 对非正数/越界值回退默认灵兽，避免 uint32 回绕出非法 typeid。
func TestPetTypeIDInvalidValues(t *testing.T) {
	bad := []interface{}{
		float64(-1), int64(0), -5,
		uint32(0), uint64(1) << 40,
		float64(1 << 40), int64(1) << 40, "4294967296",
		"-3", "abc", nil, struct{}{},
	}
	for _, v := range bad {
		if got := petTypeID(map[string]interface{}{"typeid": v}); got != defaultSummonTypeID {
			t.Errorf("petTypeID(%T(%v))=%d want=%d", v, v, got, defaultSummonTypeID)
		}
	}
	for _, tc := range []struct {
		in   interface{}
		want uint32
	}{
		{float64(11011), 11011}, // parsePets 的 JSON 形状
		{11012, 11012},
		{uint32(11013), 11013},
		{uint64(11014), 11014},
		{"11015", 11015},
	} {
		if got := petTypeID(map[string]interface{}{"typeid": tc.in}); got != tc.want {
			t.Errorf("petTypeID(%T(%v))=%d want=%d", tc.in, tc.in, got, tc.want)
		}
	}
}

// struct63 字段序是 S2C 406 的 wire 契约：前 34 个 Go 字段必须与 rpc.cfg
// 的 summon_t 逐项同序，且 cfg 本身的字段序列也不能漂移。
func TestSummonInstanceMatchesStruct63FieldOrder(t *testing.T) {
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	var st *proto.StructT
	for i := range cfg.Structs {
		if cfg.Structs[i].Name == "summon_t" {
			st = &cfg.Structs[i]
			break
		}
	}
	if st == nil {
		t.Fatal("rpc.cfg 缺少 summon_t")
	}

	wantCfg := []string{
		"summid", "typeid", "pos", "lockinfo", "name", "grade", "life", "grow",
		"exp", "hp", "maxhp", "mp", "maxmp", "att", "spe", "def",
		"qiangdi", "qiangshui", "qianghuo", "qiangfeng",
		"kangdi", "kangshui", "kanghuo", "kangfeng",
		"tattooId", "tattooTO", "jingjie", "fightpoint",
		"phy_baoji", "magic_baoji", "resid", "qinmi", "old_type_id", "rarity",
	}
	if len(st.Fields) != len(wantCfg) {
		t.Fatalf("summon_t 字段数=%d want=%d", len(st.Fields), len(wantCfg))
	}
	for i, f := range st.Fields {
		if f.FieldName != wantCfg[i] {
			t.Errorf("summon_t 第 %d 字段=%q want=%q", i, f.FieldName, wantCfg[i])
		}
	}

	wantGo := []string{
		"SummonID", "TypeID", "Pos", "LockInfo", "Name", "Grade", "Life", "Grow",
		"Exp", "HP", "MaxHP", "MP", "MaxMP", "Att", "Spe", "Def",
		"QiangDi", "QiangShui", "QiangHuo", "QiangFeng",
		"KangDi", "KangShui", "KangHuo", "KangFeng",
		"TattooID", "TattooTO", "Jingjie", "FightPoint",
		"PhyBaoji", "MagicBaoji", "Resid", "Qinmi", "OldTypeID", "Rarity",
	}
	typ := reflect.TypeOf(SummonInstance{})
	if typ.NumField() < len(wantGo) {
		t.Fatalf("SummonInstance 字段数=%d want>=%d", typ.NumField(), len(wantGo))
	}
	for i, want := range wantGo {
		if got := typ.Field(i).Name; got != want {
			t.Errorf("SummonInstance 第 %d 字段=%q want=%q", i, got, want)
		}
	}
}

// 构造函数是所有实例/槽位的唯一入口，map 与 slice 必须开箱可写。
func TestInstanceConstructorsInitializeMaps(t *testing.T) {
	fa := NewFabaoInstance(defaultFabaoTypeID)
	if fa.TypeID != defaultFabaoTypeID || fa.Jingjie != 1 || fa.Props == nil || fa.Fazhen == nil {
		t.Fatalf("NewFabaoInstance 初始化不完整: %#v", fa)
	}
	fa.Props[1] = 2

	slot := NewFazhenSlot(3)
	if slot.Index != 3 || slot.Props == nil {
		t.Fatalf("NewFazhenSlot 初始化不完整: %#v", slot)
	}
	slot.Props[4] = 5
	fa.Fazhen = append(fa.Fazhen, slot)

	s := NewSummonInstance(7, 11011)
	if s.SummonID != 7 || s.TypeID != 11011 || s.Grade != 1 || s.Jingjie != 1 || s.Neidans == nil {
		t.Fatalf("NewSummonInstance 初始化不完整: %#v", s)
	}
	s.Neidans = append(s.Neidans, NeidanSlot{ID: 1})
}

// 历史脏数据修复（2026-12-06 uid=100003 实证）：灵兽 grow 越界（100）会让
// 客户端 GROW_TO_COLOR 取到 nil、灵兽面板初始化报错打不开；重复/越界 pos
// 会让列表错位。Normalize 必须把 grow 钳回 1、把 pos 重排为 1..N。
func TestNormalizeFixesIllegalSummonGrowAndPos(t *testing.T) {
	st := &PlayerState{
		UID: 100003,
		SummonState: SummonState{Summons: []SummonInstance{
			{SummonID: 10000301, TypeID: 11011, Pos: 1, Grow: 100, Att: 140, Resid: 22001, Name: "刺灵"},
			{SummonID: 10000302, TypeID: 11012, Pos: 1, Grow: 100, Att: 120, Resid: 22002, Name: "龙尾龟"},
			{SummonID: 10000303, TypeID: 11013, Pos: 9, Grow: 1, Att: 110, Resid: 22003, Name: "彩蝶"},
		}},
	}
	st.Normalize()
	for i := range st.Summons {
		if st.Summons[i].Grow != 1 {
			t.Errorf("Summons[%d].Grow=%d want=1", i, st.Summons[i].Grow)
		}
		if got, want := st.Summons[i].Pos, int32(i+1); got != want {
			t.Errorf("Summons[%d].Pos=%d want=%d", i, got, want)
		}
	}

	// 合法数据（pos 唯一、grow 在 1..4）不能被改动。
	ok := &PlayerState{
		SummonState: SummonState{Summons: []SummonInstance{
			{SummonID: 11, TypeID: 11011, Pos: 2, Grow: 4, Att: 1, Resid: 1, Name: "a"},
			{SummonID: 12, TypeID: 11012, Pos: 1, Grow: 2, Att: 1, Resid: 1, Name: "b"},
		}},
	}
	ok.Normalize()
	if ok.Summons[0].Pos != 2 || ok.Summons[0].Grow != 4 ||
		ok.Summons[1].Pos != 1 || ok.Summons[1].Grow != 2 {
		t.Errorf("合法灵兽 pos/grow 被改动: %#v", ok.Summons)
	}
}

// S2C 406 下发兜底：即使存档里仍有越界 grow，上线值也必须是合法档位 1。
func TestBuildSummonStructMapClampsGrow(t *testing.T) {
	for _, tc := range []struct{ in, want uint32 }{
		{0, 1}, {100, 1}, {5, 1}, {1, 1}, {4, 4},
	} {
		m := BuildSummonStructMap(&SummonInstance{Grow: tc.in})
		if got := m["grow"]; got != int32(tc.want) {
			t.Errorf("Grow=%d 上线=%v want=%d", tc.in, got, tc.want)
		}
	}
}

// TestNormalizeFillsQiangAttrs 强系/法穿按等级档位归一化（2026-12-03）：
// 缺键或旧口径 982 按角色等级重算；存档显式写入的其它值（含合法 0）不改；
// iFashuChuantou/iFashuKangxing 缺键按档位补齐；Attrs 为 nil 的极老档不造表。
func TestNormalizeFillsQiangAttrs(t *testing.T) {
	st := &PlayerState{Level: 60, Attrs: map[string]uint64{"iAttack": testIAttack}}
	st.Normalize()
	tier := vxPropTierByLevel(60)
	for _, k := range qiangAttrKeys {
		if got := st.Attrs[k]; got != tier.qiang {
			t.Errorf("60 级旧档缺键 %s 应兜底 %d，实得 %d", k, tier.qiang, got)
		}
	}
	if got := st.Attrs["iFashuChuantou"]; got != tier.chuantou {
		t.Errorf("iFashuChuantou 应补 %d，实得 %d", tier.chuantou, got)
	}
	if got := st.Attrs["iFashuKangxing"]; got != tier.kangxing {
		t.Errorf("iFashuKangxing 应补 %d，实得 %d", tier.kangxing, got)
	}
	if st.Attrs["iAttack"] != testIAttack {
		t.Errorf("已有属性被 Normalize 改动: iAttack=%d", st.Attrs["iAttack"])
	}

	// 存档已有非旧口径值（含 0）必须尊重，不得覆盖。
	st2 := &PlayerState{Level: 60, Attrs: map[string]uint64{"iQiangfeng": 0, "iQiangdi": 120}}
	st2.Normalize()
	if st2.Attrs["iQiangfeng"] != 0 {
		t.Errorf("存档显式 0 被覆盖成 %d", st2.Attrs["iQiangfeng"])
	}
	if st2.Attrs["iQiangdi"] != 120 {
		t.Errorf("存档已有 iQiangdi 被覆盖成 %d", st2.Attrs["iQiangdi"])
	}
	if st2.Attrs["iQiangshui"] != tier.qiang || st2.Attrs["iQianghuo"] != tier.qiang {
		t.Errorf("其余缺失键未按档位补齐: %v", st2.Attrs)
	}

	// 旧口径 982 必须按等级重算（用户拍板「已有 982 也一起改」）。
	st982 := &PlayerState{Level: 60, Attrs: map[string]uint64{"iQiangfeng": qiangAttrDefault}}
	st982.Normalize()
	if got := st982.Attrs["iQiangfeng"]; got != tier.qiang {
		t.Errorf("旧口径 982 应重算为 %d，实得 %d", tier.qiang, got)
	}

	// Attrs nil 的极老档：不凭空造属性表。
	st3 := &PlayerState{}
	st3.Normalize()
	if st3.Attrs != nil {
		t.Errorf("Attrs 为 nil 的旧档不应被凭空造出属性表: %v", st3.Attrs)
	}
}
