package fs2server

// activity_pool.go —— 活动任务池：把「可重复的日常任务」映射到活动面板下标。
//
// 背景：questgen 生成的日常任务每条 daily_limit=1，但活动面板要「师门 20 次/天、
// 传闻 3 次/天、赏金 1 次/天」。这些任务不是剧情，玩家同一天可以反复接同族任务，
// 真正的「次数上限」是活动面板的 act_acount。
//
// 所以池任务的判定分两处改：
//   - 接取门禁（dailyLimitReachedAt）：池任务不看 quest.daily_limit，改看
//     ActivityRemaining(pool 的活动下标)；
//   - 完成钩子（FinishQuest）：池任务完成 → ActivityProgress(1)，满额自动结算赏金。
//
// 池内任务仍走 quest_engine 的接/交（槽驱动、可并行），不写 CompletedQuests，
// 只在 DailyDone 记次数；跨天由 ActivityDaily 与 DailyDone 各自清零。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"log"
	"strings"
	"sync"
)

// ActivityPool 一条活动任务池。
type ActivityPool struct {
	PoolID      string `json:"pool_id"`
	QuestPrefix string `json:"quest_prefix"`
	// ActivityID 固定映射（赏金/传闻/寻宝/大侠用）。
	ActivityID int32 `json:"activity_id,omitempty"`
	// ActivityBySchool 门派 → 活动下标（师门 21..26 用，key 是门派 id 字符串）。
	ActivityBySchool map[string]int32 `json:"activity_by_school,omitempty"`
}

// activityPoolFile 是 activity_pool.json 的顶层结构。
type activityPoolFile struct {
	SchemaVersion int            `json:"_schema_version"`
	Pools         []ActivityPool `json:"pools"`
}

var (
	activityPoolOnce sync.Once
	activityPools    []ActivityPool
	// activityPoolByPrefix：任务 id 前缀 → 池下标（加载时建，命中即返回）。
	activityPoolByPrefix map[string]int
	activityPoolErr      error
)

// loadActivityPools 从 embed/data/activity_pool.json 加载任务池（单例）。
func loadActivityPools() {
	activityPoolByPrefix = map[string]int{}
	raw, err := assets.EmbedAll.ReadFile("embed/data/activity_pool.json")
	if err != nil {
		activityPoolErr = fmt.Errorf("读 activity_pool.json: %w", err)
		log.Printf("activity_pool: %v", activityPoolErr)
		return
	}
	var f activityPoolFile
	if err := json.Unmarshal(raw, &f); err != nil {
		activityPoolErr = fmt.Errorf("解析 activity_pool.json: %w", err)
		log.Printf("activity_pool: %v", activityPoolErr)
		return
	}
	for _, p := range f.Pools {
		if p.QuestPrefix == "" {
			log.Printf("activity_pool: 池 %q 缺 quest_prefix，跳过", p.PoolID)
			continue
		}
		if p.ActivityID <= 0 && len(p.ActivityBySchool) == 0 {
			log.Printf("activity_pool: 池 %q 既无 activity_id 也无 activity_by_school，跳过", p.PoolID)
			continue
		}
		idx := len(activityPools)
		activityPools = append(activityPools, p)
		activityPoolByPrefix[p.QuestPrefix] = idx
	}
	log.Printf("activity_pool: 载入 %d 条任务池", len(activityPools))
}

// PoolForQuest 返回 quest_id 所属的活动池；未命中返回 false。
// 前缀匹配（如 fb_sjrw_bhgM001 命中 shangjin），避免逐条维护任务清单。
func PoolForQuest(questID string) (ActivityPool, bool) {
	activityPoolOnce.Do(loadActivityPools)
	if questID == "" {
		return ActivityPool{}, false
	}
	// 先精确前缀命中；无则退回「按 '_' / 字母段」无关紧要，直接线性扫最长前缀。
	var best *ActivityPool
	for i := range activityPools {
		p := &activityPools[i]
		if strings.HasPrefix(questID, p.QuestPrefix) {
			if best == nil || len(p.QuestPrefix) > len(best.QuestPrefix) {
				best = p
			}
		}
	}
	if best == nil {
		return ActivityPool{}, false
	}
	return *best, true
}

// PoolActivityID 解析池映射到的活动下标。
// 师门（activity_by_school）按玩家门派选 21..26；门派未知/未配时回落到最低下标。
func PoolActivityID(st *PlayerState, pool ActivityPool) int32 {
	if len(pool.ActivityBySchool) > 0 {
		if st != nil {
			if v, ok := pool.ActivityBySchool[itoaI32(st.School)]; ok {
				return v
			}
		}
		// 回退：取映射里的最小 activity_id（保证零门派/未配时仍能落到师门族）。
		var min int32
		for _, v := range pool.ActivityBySchool {
			if min == 0 || v < min {
				min = v
			}
		}
		return min
	}
	return pool.ActivityID
}

// isPoolQuest 判断 quest_id 是否属于活动任务池（纯前缀判断，不含 kind 过滤）。
func isPoolQuest(questID string) bool {
	_, ok := PoolForQuest(questID)
	return ok
}

// isDailyPoolQuest 判断某任务是否是「日常任务池」成员。
// 必须 kind=daily：event.json 里的 hd_macall_testM* 虽是 hd_macall 前缀、却属于
// 庆典活动（kind=event），不能计入传闻池，否则会污染活动计数与赏金。
func isDailyPoolQuest(q *QuestConfig) bool {
	return q != nil && q.Kind == "daily" && isPoolQuest(q.ID)
}

// PoolActivityIDForQuest 直接按 quest_id 解析活动下标（方便完成钩子一行拿到）。
func PoolActivityIDForQuest(st *PlayerState, questID string) (int32, bool) {
	pool, ok := PoolForQuest(questID)
	if !ok {
		return 0, false
	}
	return PoolActivityID(st, pool), true
}
