package fs2server

import (
	summonpkg "fs2server/internal/summon"
	"strings"
	"testing"
	"testing/fstest"
)

// summon_exp_table_internal_test.go —— 灵兽升级经验表守卫。
//
// 表的唯一权威来源是客户端 data/summon_next_exp.lua.dec：index 即等级，
// 客户端 iExpNext 直接按 grade 查同一张表，服务端门槛必须逐项一致，
// 否则经验条与实际升级点错位。

func TestSummonExpTableLoad(t *testing.T) {
	tbl, err := summonpkg.LoadSummonExpTable()
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(tbl) != int(summonpkg.SummonGradeMax)+1 {
		t.Fatalf("表长=%d want %d（index 0 为占位）", len(tbl), summonpkg.SummonGradeMax+1)
	}
	if tb1 := tbl[1]; tb1 != 2 {
		t.Fatalf("1 级门槛=%d want 2", tb1)
	}
	if tb120 := tbl[120]; tb120 != 146462396 {
		t.Fatalf("120 级门槛=%d want 146462396", tb120)
	}
	for g := 2; g <= int(summonpkg.SummonGradeMax); g++ {
		if tbl[g] <= tbl[g-1] {
			t.Fatalf("门槛非递增: grade=%d %d <= %d", g, tbl[g], tbl[g-1])
		}
	}
}

func TestSummonNextExpBounds(t *testing.T) {
	cases := []struct {
		grade uint32
		want  uint32
	}{
		{0, 0},
		{1, 2},
		{120, 146462396},
		{121, 0},
	}
	for _, c := range cases {
		if got := summonpkg.SummonNextExp(c.grade); got != c.want {
			t.Fatalf("summonpkg.SummonNextExp(%d)=%d want %d", c.grade, got, c.want)
		}
	}
}

func TestSummonExpTableRejectsInvalid(t *testing.T) {
	valid := make([]string, 0, 120)
	for i := 1; i <= 120; i++ {
		valid = append(valid, itoa(i*10))
	}
	writeFS := func(values []string) fstest.MapFS {
		body := `{"version":1,"values":[` + strings.Join(values, ",") + `]}`
		return fstest.MapFS{
			"embed/data/summon_next_exp.json": &fstest.MapFile{Data: []byte(body)},
		}
	}

	if _, err := summonpkg.LoadSummonExpFromFS(writeFS(valid)); err != nil {
		t.Fatalf("合法表被拒: %v", err)
	}
	if _, err := summonpkg.LoadSummonExpFromFS(writeFS(valid[:119])); err == nil {
		t.Fatal("119 项应被拒")
	}
	zeros := append([]string{}, valid...)
	zeros[5] = "0"
	if _, err := summonpkg.LoadSummonExpFromFS(writeFS(zeros)); err == nil {
		t.Fatal("含 0 应被拒")
	}
	flat := append([]string{}, valid...)
	flat[6] = flat[5]
	if _, err := summonpkg.LoadSummonExpFromFS(writeFS(flat)); err == nil {
		t.Fatal("非递增应被拒")
	}
	if _, err := summonpkg.LoadSummonExpFromFS(fstest.MapFS{}); err == nil {
		t.Fatal("缺文件应被拒")
	}
}

// itoa 避免为测试引入 strconv 的额外分支。
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
