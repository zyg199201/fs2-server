package handlers

import (
	"testing"

	"fs2server"
)

// shajie_panel_internal_test.go —— 战斗内任务面板在**三个开战入口**都要取到模板。
//
// 历史坑：PanelDesc 只在 StartBossFight 传，其余入口留空 → 数据里写了 panel_desc
// 却只有敖丙战有面板，李艮/章鱼/蚌精/口水怪全是旧描述。这里直接对真实数据断言
// 「每场东海的编成都能取到自己的模板」，并把 fightPanelDesc 的兜底行为钉住。

func TestFightPanelDescResolvesDonghai(t *testing.T) {
	flow, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	want := map[string]bool{
		"sj_dhM0012": true, "sj_dhM002": true, "sj_dhM006": true, "sj_dhM007": true,
	}
	for q, need := range want {
		got := fightPanelDesc(flow, "东海", q)
		if need && got == "" {
			t.Fatalf("%s 取不到 panel_desc（该场开战时任务栏不会刷新）", q)
		}
		if got != "" && len([]rune(got)) > 30 {
			t.Fatalf("%s panel_desc 过长: %q", q, got)
		}
	}
}

func TestFightPanelDescFallbacks(t *testing.T) {
	flow, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	if got := fightPanelDesc(nil, "东海", "sj_dhM002"); got != "" {
		t.Fatalf("nil flow 应返回空串，得到 %q", got)
	}
	if got := fightPanelDesc(flow, "东海", ""); got != "" {
		t.Fatalf("空 quest 应返回空串，得到 %q", got)
	}
	// 不存在的场次不能 panic、也不能返回别人的文案。
	if got := fightPanelDesc(flow, "东海", "sj_not_exist"); got != "" {
		t.Fatalf("不存在的场次应返回空串，得到 %q", got)
	}
}
