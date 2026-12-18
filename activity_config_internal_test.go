package fs2server

// activity_config_internal_test.go —— 活动面板配置解析校验。

import (
	actcfg "fs2server/internal/activity"
	"testing"
)

func TestActivityConfigLoad(t *testing.T) {
	cfgs := actcfg.ActivityConfigs()
	if len(cfgs) != 103 {
		t.Fatalf("活动配置应为 103 条，实得 %d", len(cfgs))
	}

	xg, ok := actcfg.ActivityByID(ActivityXuanGuanClear)
	if !ok {
		t.Fatalf("缺 id=%d 无极玄关", ActivityXuanGuanClear)
	}
	if xg.Name != "无极玄关" || xg.ACount != 90 || xg.CountStr != "层" || xg.Type != 1 {
		t.Fatalf("无极玄关配置不符：%+v", *xg)
	}

	zy, ok := actcfg.ActivityByID(ActivityZhanYaoFinish)
	if !ok {
		t.Fatalf("缺 id=%d 斩妖", ActivityZhanYaoFinish)
	}
	if zy.Name != "斩妖" || zy.ACount != 20 || zy.DownCount != 1 {
		t.Fatalf("斩妖配置不符：%+v", *zy)
	}

	strengthen, _ := actcfg.ActivityByID(ActivityEquipStrengthen)
	if strengthen == nil || strengthen.ACount != 3 || strengthen.DownCount != 0 {
		t.Fatalf("装备强化配置不符：%+v", strengthen)
	}
	lianyao, _ := actcfg.ActivityByID(ActivitySummonLianyao)
	if lianyao == nil || lianyao.ACount != 10 {
		t.Fatalf("灵兽炼妖配置不符：%+v", lianyao)
	}

	// 限时活动 act_type=3，897 不应参与。
	if first, ok := actcfg.ActivityByID(1); !ok || first.Type != 3 {
		t.Fatalf("id=1 应为 act_type=3 的限时活动：%+v", first)
	}
	// new_act_level / act_type_text 不能被误当成 act_level / act_type。
	if first, _ := actcfg.ActivityByID(1); first.Level != 25 || first.Level2 != 0 {
		t.Fatalf("id=1 等级字段解析错误：%+v", *first)
	}
}
