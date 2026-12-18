package dungeon

import (
	actcfg "fs2server/internal/activity"
	"testing"
)

func TestWaveDungeonShijuezhen(t *testing.T) {
	d, ok := WaveDungeonForActivity(88)
	if !ok {
		t.Fatal("十绝阵(88) 未载入波次配置")
	}
	if d.ID != "shijuezhen" || d.StageCount() != 10 {
		t.Fatalf("十绝阵配置异常: id=%q stages=%d", d.ID, d.StageCount())
	}
	if d.TeamMin != 1 || d.Reset != "weekly" || d.LevelReq != 60 {
		t.Fatalf("十绝阵基础字段异常: team=%d reset=%s lv=%d", d.TeamMin, d.Reset, d.LevelReq)
	}
	if d.EntryNPCID != 324 || d.EntryNPCName != "剑豪" {
		t.Fatalf("十绝阵入口异常: npc=%d(%s)", d.EntryNPCID, d.EntryNPCName)
	}
	if !d.IsLastStage(10) || d.IsLastStage(9) || d.IsLastStage(0) {
		t.Fatal("十绝阵末波判断错误")
	}
	if d.Stage(1) == nil || d.Stage(10) == nil || d.Stage(0) != nil || d.Stage(11) != nil {
		t.Fatal("十绝阵阶段越界判断错误")
	}
	last := d.Stage(10)
	if last.ExpReward <= d.Stage(1).ExpReward {
		t.Fatal("十绝阵末波奖励应大于首波")
	}
}

func TestWaveDungeonDigong(t *testing.T) {
	d, ok := WaveDungeonForActivity(61)
	if !ok {
		t.Fatal("开光地宫(61) 未载入波次配置")
	}
	if d.ID != "kaiguang_digong" || d.StageCount() != 5 {
		t.Fatalf("地宫配置异常: id=%q stages=%d", d.ID, d.StageCount())
	}
	if d.TeamMin != 3 {
		t.Fatalf("地宫 team_min 应为 3（act_team_type=3人以上组队），got %d", d.TeamMin)
	}
	if d.EntryNPCID != 270 || d.EntryNPCName != "神秘道人" {
		t.Fatalf("地宫入口异常: npc=%d(%s)", d.EntryNPCID, d.EntryNPCName)
	}
}

func TestWaveDungeonWeeklyConsistent(t *testing.T) {
	// 波次玩法必须标周常，且与活动配置 act_type_text=="周常" 一致。
	for _, id := range []int32{61, 88} {
		d, ok := WaveDungeonForActivity(id)
		if !ok {
			t.Fatalf("活动 %d 未载入波次配置", id)
		}
		if d.Reset != "weekly" {
			t.Fatalf("活动 %d 应为周常，got reset=%q", id, d.Reset)
		}
		cfg, ok := actcfg.ActivityByID(id)
		if !ok || !cfg.IsWeekly() {
			t.Fatalf("活动 %d 在活动配置里应为周常，cfg.weekly=%v", id, ok && cfg.IsWeekly())
		}
	}
}
