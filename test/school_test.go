package test

import (
	skillpkg "fs2server/internal/skill"
	"testing"

	"fs2server"
)

// test/school_test.go —— 门派反查与初始技能（对齐 Python stub_login.py:7378-7445）。

func TestIconToSchool(t *testing.T) {
	cases := map[int32]int32{
		10001: 1, 10002: 1, 10003: 6, 10004: 6,
		10005: 4, 10006: 4, 10007: 3, 10008: 3,
		10009: 5, 10010: 5, 10011: 2, 10012: 2,
		0: 1, 99999: 1, // 未知 icon 兜底镇国府
	}
	for icon, want := range cases {
		if got := fs2server.SchoolOfIcon(icon); got != want {
			t.Errorf("icon=%d -> school=%d，期望 %d", icon, got, want)
		}
	}
	if !fs2server.IsMale(10001) || fs2server.IsMale(10002) {
		t.Fatal("奇数 icon 应为男、偶数女")
	}
}

func TestSkillsForSchool(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// Python 实测：Lv60 六门派技能数 32/32/34/26/28/30。
	wantCounts := map[int32]int{1: 32, 2: 32, 3: 34, 4: 26, 5: 28, 6: 30}
	for school, want := range wantCounts {
		sk := fs2server.SkillsForSchool(data, school, 60)
		if len(sk) != want {
			t.Errorf("门派 %d Lv60 技能 %d 个，期望 %d", school, len(sk), want)
		}
	}
	// 镇国府 Lv60 抽查：战击 1110103 应在列表里，且每组只取最高级。
	sk := fs2server.SkillsForSchool(data, 1, 60)
	found := false
	for _, id := range sk {
		if id == "1110103" {
			found = true
		}
		if len(id) != 7 {
			t.Fatalf("技能 id %q 不是 7 位", id)
		}
	}
	if !found {
		t.Fatal("镇国府 Lv60 应含战击 1110103")
	}
	// Lv1 时技能应显著少于 Lv60。
	if len(fs2server.SkillsForSchool(data, 1, 1)) >= len(sk) {
		t.Fatal("Lv1 技能数应少于 Lv60")
	}
}

func TestStateNormalize(t *testing.T) {
	st := &fs2server.PlayerState{Level: 60, JIngjie: 0, Skills: []uint32{1110103, 0, 1110103}}
	st.Normalize()
	if st.SceneID != 1001 || st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("旧档坐标兜底失败: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	if st.JIngjie != 3 {
		t.Fatalf("Lv60 境界应为 3，实得 %d", st.JIngjie)
	}
	if len(st.Skills) != 1 || st.Skills[0] != 1110103 {
		t.Fatalf("技能去重失败: %v", st.Skills)
	}
}
