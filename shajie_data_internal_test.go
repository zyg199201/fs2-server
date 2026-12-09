package fs2server

import (
	"strings"
	"testing"
	"testing/fstest"
)

// shajie_data_internal_test.go —— E0 数据权威化守卫。
//
// 断言口径说明（与任务书的 12 条差异，已同步主理人）：
// 权威 const_shajie_table（排除 *_alpha）里 Type=杀劫 只有 9 条，
// 另有 fb_qszj.lua.dec 的"前世之劫"1 条，合计 10 条。
// sj_dh2 / sj_llt2 全仓只有客户端 const_task_table 任务文本，
// 没有任何 Jingjie/Time/ExitPos/InitPos 主表字段，不能臆造，故不入库。

func TestLoadShajieData(t *testing.T) {
	d, err := LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	if d == nil {
		t.Fatal("LoadShajieData 返回 nil")
	}

	// 权威条目数：9 杀劫 + 1 前世之劫（见文件头注释）。
	const wantCount = 10
	if len(d.Copies) != wantCount {
		t.Fatalf("副本数=%d want=%d（权威 const_shajie_table 非 alpha 条目）", len(d.Copies), wantCount)
	}
	if d.Meta.Count != len(d.Copies) {
		t.Fatalf("meta.count=%d 与实际 %d 不一致（导出产物自检）", d.Meta.Count, len(d.Copies))
	}
	if len(d.Names()) != wantCount {
		t.Fatalf("Names()=%d want=%d", len(d.Names()), wantCount)
	}

	// alpha 版未混入：source 字段带来源文件名，逐一排除。
	seen := map[string]bool{}
	for _, c := range d.Copies {
		if c == nil {
			t.Fatal("copies 里有 nil 项")
		}
		if strings.Contains(c.Source, "_alpha") {
			t.Fatalf("alpha 测试版混入: %s", c.Source)
		}
		if seen[c.Name] {
			t.Fatalf("副本名重复: %s", c.Name)
		}
		seen[c.Name] = true
	}
	for _, want := range []string{"轩辕坟洞", "冰冻岐山", "崇城", "东海", "玲珑塔",
		"临潼关", "梦境朝歌", "七宝乾坤", "午门法场", "前世之劫"} {
		if !seen[want] {
			t.Fatalf("缺副本 %q", want)
		}
	}
}

func TestShajieXYFD(t *testing.T) {
	d, err := LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	c := d.CopyByName("轩辕坟洞")
	if c == nil {
		t.Fatal("CopyByName(轩辕坟洞) = nil")
	}
	if c.Jingjie != 2 || c.Time != 90 {
		t.Fatalf("jingjie/time=%d/%d want 2/90", c.Jingjie, c.Time)
	}
	if len(c.ExitPos) != 3 || c.ExitPos[0] != 1005 {
		t.Fatalf("exit_pos=%v want [1005,176,34]", c.ExitPos)
	}
	if len(c.InitPos) != 3 || c.InitPos[0] != 2101 {
		t.Fatalf("init_pos=%v want [2101,12,45]", c.InitPos)
	}
	if c.Condition.Level != 21 || c.Condition.Energy != 15 {
		t.Fatalf("condition=%+v want level=21 energy=15", c.Condition)
	}
	if c.Type != "杀劫" {
		t.Fatalf("type=%q want 杀劫", c.Type)
	}
	if len(c.Process) != 2 {
		t.Fatalf("process=%d want 2", len(c.Process))
	}
	p := c.Process[0]
	if p.Boss != "怨灵" || p.Quest != "sj_xyfdM003" || p.Energy != 7 {
		t.Fatalf("process[0]=%+v", p)
	}
	if p.ExpByDifficulty["普通"] != 12000 || p.ExpByDifficulty["神话"] != 36000 {
		t.Fatalf("怨灵经验=%v want 普通=12000 神话=36000", p.ExpByDifficulty)
	}
	if !c.HasStep(1) || !c.HasStep(2) || c.HasStep(3) || c.HasStep(0) {
		t.Fatal("HasStep 边界错误：合法 step 应为 1/2")
	}
	if !c.HasDifficulty(1, "普通") || c.HasDifficulty(1, "不存在难度") {
		t.Fatal("HasDifficulty 未按数据 key 判定")
	}
}

func TestShajieDataNoMissingFields(t *testing.T) {
	d, err := LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	for _, c := range d.Copies {
		if c.Name == "" || c.Type == "" || c.Jingjie <= 0 || c.Time <= 0 {
			t.Errorf("%s 缺基本字段: %+v", c.Source, c)
		}
		if c.Condition.Level <= 0 || c.Condition.Energy < 0 {
			t.Errorf("%s condition 非法: %+v", c.Name, c.Condition)
		}
		if len(c.ExitPos) != 3 || len(c.InitPos) != 3 {
			t.Errorf("%s 坐标不是三元组: exit=%v init=%v", c.Name, c.ExitPos, c.InitPos)
		}
		if len(c.Process) == 0 {
			t.Errorf("%s 无 Process", c.Name)
		}
		for i, p := range c.Process {
			if p.Boss == "" || p.Quest == "" || p.Energy < 0 || len(p.ExpByDifficulty) == 0 {
				t.Errorf("%s process[%d] 缺字段: %+v", c.Name, i, p)
			}
		}
	}
}

func TestLoadShajieDataFromFS_Errors(t *testing.T) {
	// 空 FS：应报读文件错，不 panic。
	if _, err := LoadShajieDataFromFS(fstest.MapFS{}); err == nil {
		t.Fatal("空 FS 应返回错误")
	}
	// 坏 JSON：应报解析错。
	bad := fstest.MapFS{
		"embed/data/shajie_data.json": &fstest.MapFile{Data: []byte("{bad")},
	}
	if _, err := LoadShajieDataFromFS(bad); err == nil {
		t.Fatal("坏 JSON 应返回错误")
	}
}
