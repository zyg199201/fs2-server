package fs2server

import "testing"

// 切换职业 → 真实系号映射守卫：口径必须与客户端 logic_const.DEPART_TO_GROUP_INDEX 一致。
// 注意门派 4（西昆仑）的雷翼/重明与 DEPART_ORDER 相反：雷翼=13、重明=11。
func TestDepartForEquipGroup(t *testing.T) {
	cases := []struct {
		school int32
		idx    int
		want   int32
	}{
		// 门派 1：致命/执言/问强
		{1, 0, 11}, {1, 1, 12}, {1, 2, 13},
		// 门派 2：定远/无忧/风乱
		{2, 0, 11}, {2, 1, 12}, {2, 2, 13},
		// 门派 3：巫毒/圣巫/木正
		{3, 0, 11}, {3, 1, 12}, {3, 2, 13},
		// 门派 4：departments = 雷翼/霜骨/重明，真实系号 雷翼=13、霜骨=12、重明=11
		{4, 0, 13}, {4, 1, 12}, {4, 2, 11},
		// 门派 5：风火/仁佑/天命
		{5, 0, 11}, {5, 1, 12}, {5, 2, 13},
		// 门派 6：逍遥/混仪/太上
		{6, 0, 11}, {6, 1, 12}, {6, 2, 13},
	}
	for _, c := range cases {
		got, ok := DepartForEquipGroup(c.school, c.idx)
		if !ok || got != c.want {
			t.Fatalf("DepartForEquipGroup(%d,%d) = (%d,%v)，want (%d,true)",
				c.school, c.idx, got, ok, c.want)
		}
	}
	// 越界索引不联动
	if _, ok := DepartForEquipGroup(5, 3); ok {
		t.Fatal("越界索引应返回 false")
	}
	// 不存在的门派不联动
	if _, ok := DepartForEquipGroup(99, 0); ok {
		t.Fatal("未知门派应返回 false")
	}
}

// 614 包格式：[u32 614][i32 depart]
func TestBuildGroupCurrentPacket(t *testing.T) {
	b := BuildGroupCurrentPacket(12)
	if len(b) != 8 {
		t.Fatalf("长度 = %d，want 8", len(b))
	}
	if got := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24; got != 614 {
		t.Fatalf("pid = %d，want 614", got)
	}
}
