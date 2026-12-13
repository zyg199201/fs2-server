package fs2server

import (
	"encoding/json"
	"os"
	"testing"
)

// quest_reward_align_internal_test.go —— 主线奖励必须与客户端任务表一致
// （P0 Task 8）。服务端原来的 4500–5000 经验是占位值，客户端表里是 45–170，
// 玩家看到的面板数字与实发奖励差距 100 倍。

type clientTaskReward struct {
	Exp   int32    `json:"exp"`
	Money int32    `json:"money"`
	Items []string `json:"items"`
}

// clientTaskRewards 读客户端导出的任务表；文件不存在时跳过（CI 上可能没带该目录）。
func clientTaskRewards(t *testing.T) map[string]clientTaskReward {
	t.Helper()
	const p = "../fs2_emu_dev/data/tasks.json"
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Skipf("客户端任务表不可读，跳过：%v", err)
	}
	var doc struct {
		Tasks map[string]clientTaskReward `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("解析客户端任务表: %v", err)
	}
	return doc.Tasks
}

func TestQuestConfigRewardsMatchClientTable(t *testing.T) {
	client := clientTaskRewards(t)
	mustLoadRealQuestConfig(t)
	for _, id := range QuestIDs() {
		q, _ := QuestByID(id)
		want, ok := client[id]
		if !ok {
			continue
		}
		if q.Reward.Exp != want.Exp {
			t.Fatalf("%s exp=%d want %d", id, q.Reward.Exp, want.Exp)
		}
		if q.Reward.Money != want.Money {
			t.Fatalf("%s money=%d want %d", id, q.Reward.Money, want.Money)
		}
		if len(q.Reward.Items) != len(want.Items) {
			t.Fatalf("%s items=%v want %v", id, q.Reward.Items, want.Items)
		}
	}
}

