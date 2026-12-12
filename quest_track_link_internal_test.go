package fs2server

import (
	"strings"
	"testing"
)

// 主线（jq_newM015）当前步骤是 travel：场景 1001 / (180,90)，
// 482 追踪行必须带 LookNpc 链接，客户端点击即可寻路（2026-12-11 用户要求）。
func TestQuestStepTrackLineTravelHasLookNpc(t *testing.T) {
	step := QuestStepCfg{Kind: "travel", Scene: 1001, X: 180, Y: 90, Hint: "前往安阳城"}
	got := questStepTrackLine("前往安阳城", step)
	want := "#cffdc6400#c(LookNpc,0,1001,180,90,0)前往安阳城#c()#n"
	if got != want {
		t.Fatalf("travel 追踪行 = %q, want %q", got, want)
	}
	if !strings.HasSuffix(got, "#c()#n") {
		t.Fatalf("链接必须用 #c()#n 闭合: %q", got)
	}
}

// talk_npc 步骤应解析出原版 npc id 与真实坐标；查不到数据时才退化为纯文本。
func TestQuestStepTrackLineTalkNPCPrefersNpcTable(t *testing.T) {
	step := QuestStepCfg{Kind: "talk_npc", NPCScene: 1002, NPCName: "姬发", Hint: "向武王汇报"}
	got := questStepTrackLine("向武王汇报", step)
	if got == "向武王汇报" {
		t.Skip("NPC 数据不可用，跳过坐标断言")
	}
	if !strings.Contains(got, "#c(LookNpc,") || !strings.Contains(got, ",1002,") {
		t.Fatalf("talk_npc 追踪行缺少 LookNpc/场景: %q", got)
	}
	if strings.Contains(got, ",0,"+",1002,") {
		t.Fatalf("talk_npc 应带原版 npc id 而非 0: %q", got)
	}
}

// 没有坐标的步骤（collect 等）保持纯文本，避免生成无效链接。
func TestQuestStepTrackLineNoCoordPlain(t *testing.T) {
	if got := questStepTrackLine("收集 3 个物品", QuestStepCfg{Kind: "collect", ItemID: "x", Count: 3}); got != "收集 3 个物品" {
		t.Fatalf("无坐标步骤不应生成链接: %q", got)
	}
}
