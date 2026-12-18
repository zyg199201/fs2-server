package fs2server

// quest_config.go —— 通用主线任务链的逐节点配置（数据驱动）。
//
// 权威源：embed/data/quest_config.json。
//   - 每个 quest 是一个独立任务节点（jq_newM015「除暴安良」这类主线一环）；
//   - 链式 prev/next 闭环；
//   - 节点可含多步骤（steps[]），每步 kind ∈ {talk_npc, fight, travel, collect};
//     跟现有序章引擎 newbie_quest.json 的范式同源但独立，序章保持不动。
//
// 启动期硬约束（缺字段 / 字段非法 → 服务端直接 panic 退出）：
//   - quest_id 必须在 tasks.json（客户端导出 1697 条）里能找到；
//   - 链式 prev/next 闭环（链头 prev=null、链尾 next=null，中间互指）；
//   - 步骤 kind 必须是 4 种之一，step 内字段与 kind 匹配；
//   - NPC (scene + name) 必须在 info_world_npc 里能找到（目前 info_world_npc
//     是硬编码 map，见 npcs.go 里的 NPC 表；后续可接入 JSON 导出）。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// QuestStepCfg 是一个任务节点内的一个步骤。
// kind 与 step 内字段的对应关系：
//
//	"talk_npc"：点目标 NPC 对话；必须有 npc_scene + npc_name；
//	            可选 next_scene / next_x / next_y（对话后自动传送）
//	"fight"    ：触发一场战斗；必须有 enemy_id（怪物 res_id）；
//	            可选 enemy_count（默认 1）、fight_hp（怪血量，默认 1000）
//	"travel"   ：走到场景某坐标；必须有 scene + x + y
//	"collect"  ：收集 N 个指定物品；必须有 item_id + count
type QuestStepCfg struct {
	Kind       string `json:"kind"` // talk_npc / fight / travel / collect
	NPCScene   int32  `json:"npc_scene,omitempty"`
	NPCName    string `json:"npc_name,omitempty"`
	NextScene  int32  `json:"next_scene,omitempty"`
	NextX      int32  `json:"next_x,omitempty"`
	NextY      int32  `json:"next_y,omitempty"`
	EnemyID    string `json:"enemy_id,omitempty"`
	EnemyCount int32  `json:"enemy_count,omitempty"`
	FightHP    int32  `json:"fight_hp,omitempty"`
	// 以下三项是主线 fight 步骤的战斗表现（形象/名字/攻击），缺省有兜底。
	EnemyName   string `json:"enemy_name,omitempty"`
	EnemyShape  int32  `json:"enemy_shape,omitempty"`
	EnemyAttack int32  `json:"enemy_attack,omitempty"`
	Scene       int32  `json:"scene,omitempty"`
	X           int32  `json:"x,omitempty"`
	Y           int32  `json:"y,omitempty"`
	ItemID      string `json:"item_id,omitempty"`
	Count       int32  `json:"count,omitempty"`
	// DailyFamily 只给 "daily_done" 用：统计当天完成的日常任务条数，
	// 按 id 前缀过滤（空 = 不限，任意日常都算）。
	DailyFamily string `json:"daily_family,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// QuestReward 是任务完成时的奖励。
type QuestReward struct {
	Exp   int32    `json:"exp"`
	Money int32    `json:"money"`
	Items []string `json:"items"` // 物品 cType 列表（可为空）
}

// QuestConfig 是一个独立任务节点（jq_newM015「除暴安良」这类主线一环）。
// 与现有序章 questcfg.NewbieStageCfg 同源但独立：
//   - 序章 questcfg.NewbieStageCfg 用数字 No（1..17）定位，playerState 字段是 NewbieStage/Step；
//   - 通用 QuestConfig 用 quest_id 字符串定位，plan 新增独立字段（见后续 quest_engine.go）；
//   - 两者并存不互斥，序章保持硬编码不动。
type QuestConfig struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	LevelReq   int32          `json:"level_req"`
	JingjieReq int32          `json:"jingjie_req"`
	Prev       string         `json:"prev"` // 上一环 quest_id（链头为空串或 null）
	Next       string         `json:"next"` // 下一环 quest_id（链尾为空串或 null）
	Steps      []QuestStepCfg `json:"steps"`
	Reward     QuestReward    `json:"reward"`
	// ClientKnown=true 表示客户端本地任务表（const_task_table）里已有这个 id 的
	// 名字/类别/奖励。此时**不能**发 471：471 是整表覆盖，服务端没有的字段会被
	// 置 0（奖励显示 0 的历史 bug）。
	ClientKnown bool `json:"client_known,omitempty"`
	// Category/Background 供 471 使用：客户端表里没有的任务靠它补类别与背景。
	Category   string `json:"category,omitempty"`
	Background string `json:"background,omitempty"`
	// Cancelable=true 允许玩家用 483 放弃（主线默认 false）。
	Cancelable bool `json:"cancelable,omitempty"`
	// Kind 是任务大类：mainline（主线章回）/ side（支线剧情）/ daily（日常周常）。
	// 空 = 未标注（老配置）。主线有唯一长链，支线按剧情族各自成链，日常可重复。
	Kind string `json:"kind,omitempty"`
	// DailyLimit/WeeklyLimit 是日常任务当日/当周可完成次数（0 = 不限）。
	DailyLimit  int32 `json:"daily_limit,omitempty"`
	WeeklyLimit int32 `json:"weekly_limit,omitempty"`
	// 活动任务的投放窗口（kind=event）：
	//   EventKind=weekend → 周六/周日全天开放；
	//   EventKind=rotate  → ISO 周号 % EventCycle == EventSlot 时开放；
	//   空 → 不限制（老配置/非活动任务）。
	EventKind  string `json:"event_kind,omitempty"`
	EventSlot  int32  `json:"event_slot,omitempty"`
	EventCycle int32  `json:"event_cycle,omitempty"`
	// Lyric 交任务时要播的歌词（477/475 面板用，取自客户端任务表“歌词”列）。
	Lyric []string `json:"lyric,omitempty"`
}

// questConfigFile 是 JSON 的顶层结构。
type questConfigFile struct {
	SchemaVersion int                     `json:"_schema_version"`
	Source        string                  `json:"_source"`
	Note          string                  `json:"_note"`
	Quests        []QuestConfig           `json:"quests"`
	byID          map[string]*QuestConfig `json:"-"` // 启动期构建的索引
}

var (
	questCfgOnce sync.Once
	questFile    *questConfigFile
	questCfgErr  error
)

// LoadQuestConfig 从 embed/data/quest_config.json 加载任务链配置（单例）。
// 启动期校验失败时设 questCfgErr，调用方通过 MustLoadQuestConfig 触发 panic。
func LoadQuestConfig() error {
	questCfgOnce.Do(func() {
		questFile, questCfgErr = loadQuestConfigFromFS(assets.EmbedAll)
	})
	return questCfgErr
}

// MustLoadQuestConfig 启动期硬加载：LoadQuestConfig 失败时 panic，保证非法配置不会带起服务。
func MustLoadQuestConfig() {
	if err := LoadQuestConfig(); err != nil {
		panic(fmt.Errorf("quest_config.json 非法：%w", err))
	}
}

// loadQuestConfigFromFS 从给定 FS 加载（测试可注入内存 FS）。
// 同时设置全局 questFile，让 QuestByID / QuestIDs 等查询函数可以直接用。
func loadQuestConfigFromFS(fsys fs.FS) (*questConfigFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/quest_config.json")
	if err != nil {
		return nil, fmt.Errorf("读 quest_config.json: %w", err)
	}
	var f questConfigFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析 quest_config.json: %w", err)
	}
	// 主线分片（cmd/questgen 生成）：embed/data/quests/*.json，按 id 覆盖基础配置。
	// 分片优先，方便重新生成主线而不动手写的老 51 条。
	if err := mergeQuestShards(fsys, &f); err != nil {
		return nil, err
	}
	if len(f.Quests) == 0 {
		return nil, fmt.Errorf("quest_config.json quests 为空")
	}
	f.byID = make(map[string]*QuestConfig, len(f.Quests))
	// 先注册全部节点，再做链式校验：否则 validate 时 next/prev 目标还没进
	// byID，正常配置也会误报“暂未配置”（2026-12-11 测试日志确认）。
	for i := range f.Quests {
		q := &f.Quests[i]
		if q.ID == "" {
			return nil, fmt.Errorf("quest_config.json 第 %d 个节点缺 id", i+1)
		}
		if _, dup := f.byID[q.ID]; dup {
			return nil, fmt.Errorf("quest_config.json 有重复 quest_id: %s", q.ID)
		}
		f.byID[q.ID] = q
	}
	for i := range f.Quests {
		q := &f.Quests[i]
		if err := validateQuest(q, &f); err != nil {
			return nil, fmt.Errorf("quest_config.json 节点 %q: %w", q.ID, err)
		}
	}
	questFile = &f // 让 QuestByID / QuestIDs 等查得到
	return &f, nil
}

// questShardFile 是主线分片的顶层结构（与 questgen.shardDoc 一致）。
type questShardFile struct {
	SchemaVersion int                     `json:"_schema_version"`
	Source        string                  `json:"_source"`
	Quests        []questConfigShardQuest `json:"quests"`
}

// questConfigShardQuest 是分片里的一条任务（QuestConfig + 等价组）。
type questConfigShardQuest struct {
	QuestConfig
	Equiv []string `json:"equiv,omitempty"`
}

// mergeQuestShards 把 embed/data/quests/*.json 合并进基础配置。
//   - 同 id 时**分片覆盖**（分片是生成物，代表最新主线定义）；
//   - 分片里声明的等价 id（同一剧情的旧版本 id）从基础配置里剔除，
//     否则会以「链外的第二份剧情」留在配置里，导致多个链头、线索乱跳。
func mergeQuestShards(fsys fs.FS, f *questConfigFile) error {
	names, err := fs.Glob(fsys, "embed/data/quests/*.json")
	if err != nil {
		return fmt.Errorf("枚举任务分片: %w", err)
	}
	if len(names) == 0 {
		return nil
	}
	var shards []questShardFile
	equiv := map[string]bool{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("读任务分片 %s: %w", name, err)
		}
		var s questShardFile
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("解析任务分片 %s: %w", name, err)
		}
		for _, q := range s.Quests {
			if q.ID == "" {
				return fmt.Errorf("任务分片 %s 有节点缺 id", name)
			}
			for _, e := range q.Equiv {
				equiv[e] = true
			}
		}
		shards = append(shards, s)
	}
	// 先剔除等价旧节点，再按 id 覆盖/追加。
	kept := f.Quests[:0]
	for _, q := range f.Quests {
		if equiv[q.ID] {
			continue
		}
		kept = append(kept, q)
	}
	f.Quests = kept
	byID := make(map[string]int, len(f.Quests))
	for i := range f.Quests {
		byID[f.Quests[i].ID] = i
	}
	for _, s := range shards {
		for _, q := range s.Quests {
			if i, ok := byID[q.ID]; ok {
				f.Quests[i] = q.QuestConfig
				continue
			}
			f.Quests = append(f.Quests, q.QuestConfig)
			byID[q.ID] = len(f.Quests) - 1
		}
	}
	return nil
}

// validateQuest 校验单个任务节点。客户端 Lua 提供的展示层元数据（任务名/经验/背景）
// 不做启动期强校验——缺任务 id 对应记录时警告但不报错（引擎会在接任务时拒接）。
func validateQuest(q *QuestConfig, all *questConfigFile) error {
	// 链式校验：prev / next 指向存在的 id（空串视为 nil）。
	// 允许 P1 只补链的一段（比如只补 M015 / M017 / M028），prev / next 指向
	// 暂缺失的节点时只警告不报错（链式完整性由后续补齐，Step 1 只做节点级校验）。
	if q.Prev != "" {
		if _, ok := all.byID[q.Prev]; !ok {
			fmt.Printf("quest_config: 警告 节点 %q prev=%q 暂未配置\n", q.ID, q.Prev)
		}
	}
	if q.Next != "" {
		if _, ok := all.byID[q.Next]; !ok {
			fmt.Printf("quest_config: 警告 节点 %q next=%q 暂未配置\n", q.ID, q.Next)
		}
	}
	// 步骤
	if len(q.Steps) == 0 {
		return fmt.Errorf("没有 steps")
	}
	prevIsTravel := false // travel 之后的 talk_npc 不能有 next_scene（travel 已在场景里）
	for i, s := range q.Steps {
		if err := validateStep(s, prevIsTravel); err != nil {
			return fmt.Errorf("step[%d]: %w", i, err)
		}
		prevIsTravel = (s.Kind == "travel")
	}
	return nil
}

// validateStep 校验单个步骤。
func validateStep(s QuestStepCfg, prevIsTravel bool) error {
	switch s.Kind {
	case "talk_npc":
		if s.NPCScene == 0 {
			return fmt.Errorf("talk_npc 缺 npc_scene")
		}
		if s.NPCName == "" {
			return fmt.Errorf("talk_npc 缺 npc_name")
		}
		if prevIsTravel && s.NextScene != 0 {
			return fmt.Errorf("travel 后的 talk_npc 不应配 next_scene（travel 已在场景）")
		}
		// 启动期查 NPCData——引用的 NPC 必须真实存在于 info_world_npc.lua.dec。
		// NPCData 此时应该已加载（main.go 里 LoadNPCData 在 MustLoadQuestConfig 之前）。
		if nd, err := LoadNPCData(); err == nil && nd != nil {
			if _, ok := nd.NPCByNameAndScene(s.NPCName, s.NPCScene); !ok {
				return fmt.Errorf("talk_npc 引用不存在的 NPC: name=%q scene=%d", s.NPCName, s.NPCScene)
			}
		}
	case "fight":
		if s.EnemyID == "" {
			return fmt.Errorf("fight 缺 enemy_id")
		}
		if s.EnemyCount < 0 {
			return fmt.Errorf("fight enemy_count 不能为负")
		}
	case "travel":
		if s.Scene == 0 || s.X == 0 || s.Y == 0 {
			return fmt.Errorf("travel 缺 scene / x / y")
		}
	case "collect":
		if s.ItemID == "" {
			return fmt.Errorf("collect 缺 item_id")
		}
		if s.Count <= 0 {
			return fmt.Errorf("collect count 必须 > 0")
		}
	// daily_done：当天完成的日常任务条数达标（【升级推荐】清单）。
	// daily_kill：当天普通战斗胜利场次达标（【升级推荐】的每日历练）。
	case "daily_done":
		if s.Count <= 0 {
			return fmt.Errorf("daily_done count 必须 > 0")
		}
	case "daily_kill":
		if s.Count <= 0 {
			return fmt.Errorf("daily_kill count 必须 > 0")
		}
	// daily_party_kill：当天「队伍≥2 人」的普通战斗胜利场次（阵法修炼）。
	case "daily_party_kill":
		if s.Count <= 0 {
			return fmt.Errorf("daily_party_kill count 必须 > 0")
		}
	default:
		return fmt.Errorf("kind=%q 非法（只允许 talk_npc / fight / travel / collect / daily_done / daily_kill / daily_party_kill）", s.Kind)
	}
	return nil
}

// QuestByID 按 quest_id 取配置（nil = 没加载或不存在）。
func QuestByID(id string) (*QuestConfig, bool) {
	if questFile == nil {
		return nil, false
	}
	q, ok := questFile.byID[id]
	return q, ok
}

// QuestIDs 返回全部 quest_id（便于迭代校验 / NPC 菜单查询）。
func QuestIDs() []string {
	if questFile == nil {
		return nil
	}
	out := make([]string, 0, len(questFile.Quests))
	for _, q := range questFile.Quests {
		out = append(out, q.ID)
	}
	return out
}

// MainlineQuestIDs 返回主线节点 id（kind=mainline），按配置顺序。
// 支线（side）各自成链、多个链头，主线的「唯一链头」断言与面板分组都得先按
// kind 过滤，否则会把支线链头算进来。
func MainlineQuestIDs() []string {
	if questFile == nil {
		return nil
	}
	out := make([]string, 0, len(questFile.Quests))
	for _, q := range questFile.Quests {
		if q.Kind == "mainline" {
			out = append(out, q.ID)
		}
	}
	return out
}

// QuestsInChain 沿 prev/next 遍历一条链，返回有序节点列表。
// startID 可以是链头、链中、链尾任意一环，返回按链头→链尾顺序排列。
func QuestsInChain(startID string) []*QuestConfig {
	if questFile == nil {
		return nil
	}
	// 先追到链头
	cur := startID
	seen := map[string]bool{}
	for {
		q, ok := questFile.byID[cur]
		if !ok {
			break
		}
		if seen[cur] {
			return nil // 环
		}
		seen[cur] = true
		if q.Prev == "" {
			break
		}
		cur = q.Prev
	}
	// 从链头往后
	var out []*QuestConfig
	cur = ""
	// 找链头
	for id, q := range questFile.byID {
		if q.Prev == "" {
			cur = id
			break
		}
	}
	if cur == "" {
		return nil // 无链头，配置坏了
	}
	visited := map[string]bool{}
	for cur != "" {
		if visited[cur] {
			break
		}
		visited[cur] = true
		q := questFile.byID[cur]
		out = append(out, q)
		if q.Next == "" {
			break
		}
		cur = q.Next
	}
	return out
}
