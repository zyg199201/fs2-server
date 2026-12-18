package fs2server

import (
	"encoding/json"
	"testing"
)

func neidanTestState() *PlayerState {
	return &PlayerState{
		UID: 90001,
		SummonState: SummonState{Summons: []SummonInstance{
			{SummonID: 7, Grade: 1, TalentInit: true},
			{SummonID: 8, Grade: 45, TalentInit: true},
		}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 1, TypeID: 1001, SType: "ND01001", OwnerID: -1, Pos: 1, Level: 1},
			{ID: 2, TypeID: 1001, SType: "ND01001", OwnerID: 7, Pos: 1, Level: 1},
		}},
	}
}

// TestNeidanCapOf 英雄格数兜底：零值 15、上限 20。
func TestNeidanCapOf(t *testing.T) {
	cases := []struct {
		in, want int32
	}{{0, 0}, {-3, 0}, {5, 5}, {8, 8}, {30, 20}}
	for _, tc := range cases {
		st := &PlayerState{NeidanState: NeidanState{NeidanCap: tc.in}}
		if got := NeidanCapOf(st); got != tc.want {
			t.Fatalf("NeidanCap=%d → %d，期望 %d", tc.in, got, tc.want)
		}
	}
	if got := NeidanCapOf(nil); got != 0 {
		t.Fatalf("nil state cap=%d，期望 0", got)
	}
}

// TestNeidanSummonCap 灵兽格数按等级派生的境界：min(5, 境界)。
func TestNeidanSummonCap(t *testing.T) {
	cases := []struct {
		grade uint32
		want  int32
	}{{1, 1}, {20, 1}, {21, 2}, {40, 2}, {41, 3}, {60, 3}, {61, 4}, {90, 4}, {91, 5}, {120, 5}}
	for _, tc := range cases {
		s := &SummonInstance{Grade: tc.grade}
		if got := NeidanSummonCap(s); got != tc.want {
			t.Fatalf("Grade=%d cap=%d，期望 %d", tc.grade, got, tc.want)
		}
	}
	if got := NeidanSummonCap(nil); got != 0 {
		t.Fatalf("nil 灵兽 cap=%d，期望 0", got)
	}
}

// TestNeidanNormalize 旧档迁移：Pos 0→1、重复顺延、Level/Exp 钳制、TypeID 重算、非法 owner 退回英雄。
func TestNeidanNormalize(t *testing.T) {
	st := neidanTestState()
	st.NeidanPack = []NeidanSlot{
		{ID: 1, TypeID: 1, SType: "ND01001", OwnerID: -1, Pos: 0, Level: 0},
		{ID: 2, TypeID: 1, SType: "ND01001", OwnerID: -1, Pos: 1, Level: 13, Exp: 77},
		{ID: 3, TypeID: 1, SType: "ND01001", OwnerID: 999, Pos: 4, Level: 1},
		{ID: 4, TypeID: 1, SType: "ND01001", OwnerID: 7, Pos: 2, Level: 12, Exp: 9},
	}
	st.NormalizeNeidan()

	// 未开格保持 0（不再凭空补默认格数）。
	if st.NeidanCap != 0 {
		t.Fatalf("NeidanCap=%d，期望 0", st.NeidanCap)
	}
	// 第 1 枚 Pos=0 迁移到 1；第 2 枚 Pos=1 与之冲突，顺延到 2。
	if st.NeidanPack[0].Pos != 1 {
		t.Fatalf("POS0 迁移后 pos=%d，期望 1", st.NeidanPack[0].Pos)
	}
	if st.NeidanPack[1].Pos != 2 {
		t.Fatalf("重复 Pos 顺延后 pos=%d，期望 2", st.NeidanPack[1].Pos)
	}
	if st.NeidanPack[0].Level != 1 {
		t.Fatalf("Level=0 应迁移为 1，得到 %d", st.NeidanPack[0].Level)
	}
	if st.NeidanPack[1].Level != 12 || st.NeidanPack[1].Exp != 0 {
		t.Fatalf("Level=13/Exp=77 应钳成 12/0，得到 %d/%d", st.NeidanPack[1].Level, st.NeidanPack[1].Exp)
	}
	if st.NeidanPack[2].OwnerID != -1 {
		t.Fatalf("不存在的灵兽 owner 应退回英雄，得到 %d", st.NeidanPack[2].OwnerID)
	}
	if st.NeidanPack[3].Level != 12 || st.NeidanPack[3].Exp != 0 {
		t.Fatalf("12 级经验应清零，得到 %d/%d", st.NeidanPack[3].Level, st.NeidanPack[3].Exp)
	}
	for _, s := range st.NeidanPack {
		if s.TypeID != 1001 {
			t.Fatalf("TypeID 未按 SType 重算：%+v", s)
		}
	}

	// 幂等：再跑一次不改变任何字段。
	before, _ := json.Marshal(st.NeidanPack)
	st.NormalizeNeidan()
	after, _ := json.Marshal(st.NeidanPack)
	if string(before) != string(after) {
		t.Fatalf("NormalizeNeidan 非幂等：\n%s\n%s", before, after)
	}
}

// TestNeidanNormalizeCapClamp cap 越界写回 20。
func TestNeidanNormalizeCapClamp(t *testing.T) {
	st := &PlayerState{NeidanState: NeidanState{NeidanCap: 30}}
	st.NormalizeNeidan()
	if st.NeidanCap != NeidanMaxCap {
		t.Fatalf("NeidanCap=%d，期望 %d", st.NeidanCap, NeidanMaxCap)
	}
}

// TestNeidanOwnerCapAndFreePos 槽位查询：英雄用 NeidanCap，灵兽用境界派生值。
func TestNeidanOwnerCapAndFreePos(t *testing.T) {
	st := neidanTestState()
	st.NeidanCap = 3
	if got := NeidanOwnerCap(st, -1); got != 3 {
		t.Fatalf("英雄 cap=%d，期望 3", got)
	}
	if got := NeidanOwnerCap(st, 7); got != 1 {
		t.Fatalf("灵兽 7 cap=%d，期望 1", got)
	}
	if got := NeidanOwnerCap(st, 8); got != 3 {
		t.Fatalf("灵兽 8 cap=%d，期望 3", got)
	}
	if got := NeidanOwnerCap(st, 999); got != 0 {
		t.Fatalf("未知 owner cap=%d，期望 0", got)
	}

	st.NeidanPack = []NeidanSlot{
		{ID: 1, OwnerID: -1, Pos: 1},
		{ID: 2, OwnerID: -1, Pos: 3},
	}
	if got := NeidanFreePos(st, -1); got != 2 {
		t.Fatalf("英雄空位=%d，期望 2", got)
	}
	st.NeidanPack = append(st.NeidanPack, NeidanSlot{ID: 3, OwnerID: -1, Pos: 2})
	if got := NeidanFreePos(st, -1); got != 4 {
		t.Fatalf("满格应返回 cap+1=4，得到 %d", got)
	}
}

// TestNeidanNormalizeCalledByNormalize 确认 Normalize 入口会顺带迁移内丹。
func TestNeidanNormalizeCalledByNormalize(t *testing.T) {
	st := &PlayerState{
		UID: 90002,
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 1, TypeID: 1, SType: "ND01001", OwnerID: -1, Pos: 0, Level: 0},
		}},
	}
	st.Normalize()
	if st.NeidanCap != 0 {
		t.Fatalf("Normalize 后 NeidanCap=%d，期望 0（未开格）", st.NeidanCap)
	}
	if st.NeidanPack[0].Pos != 1 || st.NeidanPack[0].Level != 1 || st.NeidanPack[0].TypeID != 1001 {
		t.Fatalf("Normalize 未迁移内丹：%+v", st.NeidanPack[0])
	}
}
