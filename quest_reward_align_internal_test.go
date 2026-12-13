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
		// 客户端经验为 0 的节点允许服务端补发：四章二回起共 38 个主线节点
		// 在原表里经验/金钱/道具全空（导出脚本也是 `任务经验奖励 = 0`），
		// 但门槛写到 40/45/50 级，照抄会让主线自 37 级起彻底断档。
		// 补发只补 exp，且只在 kind=mainline 上；非主线仍必须与客户端一致。
		if want.Exp > 0 {
			if q.Reward.Exp != want.Exp {
				t.Fatalf("%s exp=%d want %d", id, q.Reward.Exp, want.Exp)
			}
		} else if q.Reward.Exp != 0 && q.Kind != "mainline" {
			t.Fatalf("%s exp=%d 客户端为 0，只有主线允许补发", id, q.Reward.Exp)
		}
		if q.Reward.Money != want.Money {
			t.Fatalf("%s money=%d want %d", id, q.Reward.Money, want.Money)
		}
		if len(q.Reward.Items) != len(want.Items) {
			t.Fatalf("%s items=%v want %v", id, q.Reward.Items, want.Items)
		}
	}
}

