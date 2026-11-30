package fs2server

import "testing"

// 五行（强X）/ 抗性 10 列的赋值路径单测。
//
// test/golden/migrate_test.db 的 schema 是 brief 缩减版，不含
// qiangdi/kangshui 等列，端到端测试走的是 rowToState 的"缺列即跳过"
// 分支，这里直接构造列名+值覆盖真实的赋值分支。
//
// 见 accounts.py::_init_schema（五行/抗性 10 列 + ALTER 补列）。
func TestMigrateCharacterFiveElements(t *testing.T) {
	cols := []string{
		"id", "name", "ums",
		"qiangdi", "qiangshui", "qiangfeng", "qianghuo",
		"kangdi", "kangshui", "kangfeng", "kanghuo",
		"fashu_chuantou", "baoji",
	}
	vals := []interface{}{
		int64(1), "测试", "ums1",
		int64(100), int64(200), int64(300), int64(400),
		int64(50), int64(60), int64(70), int64(80),
		int64(90), int64(110),
	}

	st := rowToState(cols, vals)

	if st.UID != 1 || st.Name != "测试" || st.UMS != "ums1" {
		t.Fatalf("scalar fields uid=%d name=%q ums=%q", st.UID, st.Name, st.UMS)
	}

	want := map[string]uint64{
		"iQiangdi":       100,
		"iQiangshui":     200,
		"iQiangfeng":     300,
		"iQianghuo":      400,
		"iKangdi":        50,
		"iKangshui":      60,
		"iKangfeng":      70,
		"iKanghuo":       80,
		"iFashuChuantou": 90,
		"iBaoji":         110,
	}
	for k, v := range want {
		if got := st.Attrs[k]; got != v {
			t.Errorf("Attrs[%s]=%d want=%d", k, got, v)
		}
	}
	if len(st.Attrs) != len(want) {
		t.Errorf("Attrs len=%d want=%d (%v)", len(st.Attrs), len(want), st.Attrs)
	}

	// migrateCharacter 是 map 入参包装，底层与 rowToState 共用同一份映射。
	// 单独跑一遍，确认两条入口都覆盖这 10 列。
	row := map[string]interface{}{
		"id":             int64(7),
		"name":           "五行",
		"ums":            "ums7",
		"qiangdi":        int64(1),
		"qiangshui":      int64(2),
		"qiangfeng":      int64(3),
		"qianghuo":       int64(4),
		"kangdi":         int64(5),
		"kangshui":       int64(6),
		"kangfeng":       int64(7),
		"kanghuo":        int64(8),
		"fashu_chuantou": int64(9),
		"baoji":          int64(10),
	}
	st2 := migrateCharacter(row)
	if st2.UID != 7 || st2.Name != "五行" || st2.UMS != "ums7" {
		t.Fatalf("map entry uid=%d name=%q ums=%q", st2.UID, st2.Name, st2.UMS)
	}
	want2 := map[string]uint64{
		"iQiangdi": 1, "iQiangshui": 2, "iQiangfeng": 3, "iQianghuo": 4,
		"iKangdi": 5, "iKangshui": 6, "iKangfeng": 7, "iKanghuo": 8,
		"iFashuChuantou": 9, "iBaoji": 10,
	}
	for k, v := range want2 {
		if got := st2.Attrs[k]; got != v {
			t.Errorf("migrateCharacter Attrs[%s]=%d want=%d", k, got, v)
		}
	}
}
