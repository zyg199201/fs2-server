package questgen

import "testing"

// config_internal_test.go —— 章回锚定与等级门槛（P1 Task 3）。

func TestChapterConfigsCoverAllSixteen(t *testing.T) {
	cfgs := ChapterConfigs()
	if len(cfgs) != 16 {
		t.Fatalf("章回配置应 16 条，实得 %d", len(cfgs))
	}
	first, ok := ChapterOf("【一章一回】商纣无道民生怨")
	if !ok || first.Anchor != 1001 || first.LevelReq != 1 {
		t.Fatalf("首章配置错误: %+v ok=%v", first, ok)
	}
	last, ok := ChapterOf("【四章五回】西岐迎战四天王")
	if !ok || last.LevelReq != 50 {
		t.Fatalf("末章配置错误: %+v ok=%v", last, ok)
	}
	for i := 1; i < len(cfgs); i++ {
		if cfgs[i].LevelReq < cfgs[i-1].LevelReq {
			t.Fatalf("等级门槛必须单调不减: %d < %d", cfgs[i].LevelReq, cfgs[i-1].LevelReq)
		}
	}
}

func TestChapterOfUnknown(t *testing.T) {
	if _, ok := ChapterOf("【九章九回】不存在"); ok {
		t.Fatal("未知章回应返回 false")
	}
}
