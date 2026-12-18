package bag

// gift_reward.go —— 礼包（LH 前缀）打开后的奖励配置。
//
// 客户端 info_gift_item 只有名称/图标/描述，没有「礼包内容」字段；原版服务端
// 的礼包奖励表也不在客户端数据里。这里用一份显式配置承接已经确认的礼包，
// 未配置的礼包在 GM 物品可用性里会标成「礼包内容未配置」，避免右键静默无反应。
//
// 配置与 item_use_rules.json 同目录，走 assets.EmbedAll 读取；加载失败只影响礼包，
// 不影响其他物品使用路径。

import (
	"encoding/json"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"sync"
)

// GiftReward 是打开礼包后发放的一件物品。
type GiftReward struct {
	CType  string `json:"cType"`
	Amount uint32 `json:"amount"`
}

type giftRewardFile struct {
	Version int                       `json:"version"`
	Gifts   map[string]giftRewardJSON `json:"gifts"`
}

type giftRewardJSON struct {
	Rewards []GiftReward `json:"rewards"`
}

var (
	giftRewardOnce   sync.Once
	giftRewardByType map[string][]GiftReward
)

func loadGiftRewards() {
	giftRewardByType = map[string][]GiftReward{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/gift_rewards.json")
	if err != nil {
		log.Printf("gift_reward: 读取配置失败: %v", err)
		return
	}
	var f giftRewardFile
	if err := json.Unmarshal(raw, &f); err != nil {
		log.Printf("gift_reward: 解析配置失败: %v", err)
		return
	}
	for gift, cfg := range f.Gifts {
		if gift == "" || len(cfg.Rewards) == 0 {
			log.Printf("gift_reward: 礼包 %q 没有奖励，跳过", gift)
			continue
		}
		out := make([]GiftReward, 0, len(cfg.Rewards))
		for _, r := range cfg.Rewards {
			if r.CType == "" || r.Amount == 0 {
				log.Printf("gift_reward: 礼包 %s 的奖励项非法 %+v，跳过该礼包", gift, r)
				out = nil
				break
			}
			if _, ok := ItemMetaOf(r.CType); !ok {
				log.Printf("gift_reward: 礼包 %s 的奖励 %s 不在物品表，跳过该礼包", gift, r.CType)
				out = nil
				break
			}
			out = append(out, r)
		}
		if len(out) > 0 {
			giftRewardByType[gift] = out
		}
	}
}

// GiftRewardsFor 返回礼包打开后的奖励；未配置返回 nil。
// 返回副本，调用方不能改到全局配置。
func GiftRewardsFor(cType string) []GiftReward {
	giftRewardOnce.Do(loadGiftRewards)
	src := giftRewardByType[cType]
	if len(src) == 0 {
		return nil
	}
	out := make([]GiftReward, len(src))
	copy(out, src)
	return out
}
