package fs2server

// wanshou_quest.go —— 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004）。
//
// 客户端证据：
//   - _offline/exported/data/info/mission/cg_wszd.lua.dec：四个阶段任务
//     [常规]万兽之鼎，奖励描述「丰厚灵兽经验值」，exp/money/items 均为 0；
//   - _offline/exported/data/info/info_routine_task.lua.dec：npcid=170、
//     level_low=41、auto_team=是、奖励「灵兽经验」；
//   - _offline/exported/data/info/mission/init.lua.dec 已 fs_require cg_wszd。
//
// 任务奖励数值客户端没有明文，本文件集中定义服务端推导口径：
// 灵兽当前升级门槛的 1/10，钳 5000–500000；满级时门槛为 0，按 5000 保底，
// 由调用方转存灵葫。数值集中在此，真机后再调。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	summonpkg "fs2server/internal/summon"
	"io/fs"
	"log"
	"sync"
)

const (
	// WanshouNPCID 灵兽仙子的客户端 npc id（info_routine_task npcid=170）。
	WanshouNPCID int32 = 170

	// wanshouExpDivisor / Min / Max 是任务奖励的服务端推导参数。
	// 客户端只写「丰厚灵兽经验值」，没有明文数值（cg_wszd.lua.dec）。
	wanshouExpDivisor uint64 = 10
	wanshouExpMin     uint32 = 5000
	wanshouExpMax     uint32 = 500000
)

// WanshouStage 是万兽鼎任务的一个阶段（对应一个客户端任务 id）。
type WanshouStage struct {
	ID      string `json:"id"`
	Monster string `json:"monster"`
	NPCID   int32  `json:"npc_id"`
	Desc    string `json:"desc"`
}

// WanshouQuestData 是 embed/data/wanshou_quest.json 的顶层结构。
type WanshouQuestData struct {
	Version  int            `json:"version"`
	NPCID    int32          `json:"npc_id"`
	LevelMin uint32         `json:"level_min"`
	KillNeed uint32         `json:"kill_need"`
	Stages   []WanshouStage `json:"stages"`
}

var (
	wanshouOnce sync.Once
	wanshouData *WanshouQuestData
	wanshouErr  error
)

// LoadWanshouQuest 加载并强校验万兽鼎任务表（单例）。
// 校验依赖 npcs.json：每个阶段的 npc_id 必须在对应场景存在且名字一致。
func LoadWanshouQuest() (*WanshouQuestData, error) {
	wanshouOnce.Do(func() {
		wanshouData, wanshouErr = loadWanshouQuestFromFS(assets.EmbedAll)
	})
	return wanshouData, wanshouErr
}

// MustLoadWanshouQuest 启动强校验：配置缺失/非法直接退出。
func MustLoadWanshouQuest() {
	if _, err := LoadWanshouQuest(); err != nil {
		log.Fatalf("wanshou_quest: 配置加载失败: %v", err)
	}
}

// WanshouQuestStages 返回阶段表只读快照；未加载时返回 nil。
func WanshouQuestStages() []WanshouStage {
	if wanshouData == nil {
		return nil
	}
	return wanshouData.Stages
}

// WanshouQuestLevelMin 返回接取等级门槛；未加载时返回 0。
func WanshouQuestLevelMin() uint32 {
	if wanshouData == nil {
		return 0
	}
	return wanshouData.LevelMin
}

// WanshouQuestKillNeed 返回单阶段击杀需求；未加载时返回 0。
func WanshouQuestKillNeed() uint32 {
	if wanshouData == nil {
		return 0
	}
	return wanshouData.KillNeed
}

// WanshouQuestNPCID 返回发布任务的 NPC id；未加载时回退常量。
func WanshouQuestNPCID() int32 {
	if wanshouData == nil {
		return WanshouNPCID
	}
	return wanshouData.NPCID
}

// WanshouStageByID 按任务 id 查阶段。
func WanshouStageByID(id string) (WanshouStage, bool) {
	if wanshouData == nil || id == "" {
		return WanshouStage{}, false
	}
	for _, s := range wanshouData.Stages {
		if s.ID == id {
			return s, true
		}
	}
	return WanshouStage{}, false
}

// WanshouStageForMonster 按魔念名字查阶段（菜单判断「这只怪是不是当前目标」）。
func WanshouStageForMonster(name string) (WanshouStage, bool) {
	if wanshouData == nil || name == "" {
		return WanshouStage{}, false
	}
	for _, s := range wanshouData.Stages {
		if s.Monster == name {
			return s, true
		}
	}
	return WanshouStage{}, false
}

// WanshouFirstStage 返回一轮的第一个阶段（贪念）。每轮都从这里开始，
// 不按完成次数轮转。
func WanshouFirstStage() (WanshouStage, bool) {
	if wanshouData == nil || len(wanshouData.Stages) == 0 {
		return WanshouStage{}, false
	}
	return wanshouData.Stages[0], true
}

// WanshouStageAfter 返回当前阶段的下一阶段；最后一阶段返回 false（本轮结束）。
func WanshouStageAfter(id string) (WanshouStage, bool) {
	if wanshouData == nil || id == "" {
		return WanshouStage{}, false
	}
	for i, s := range wanshouData.Stages {
		if s.ID != id {
			continue
		}
		if i+1 >= len(wanshouData.Stages) {
			return WanshouStage{}, false
		}
		return wanshouData.Stages[i+1], true
	}
	return WanshouStage{}, false
}

// WanshouStageIndex 返回阶段在轮内的 0-based 序号；非法返回 -1。
func WanshouStageIndex(id string) int {
	if wanshouData == nil || id == "" {
		return -1
	}
	for i, s := range wanshouData.Stages {
		if s.ID == id {
			return i
		}
	}
	return -1
}

// WanshouIsLastStage 判断是否本轮最后一个阶段（嗔念）。
func WanshouIsLastStage(id string) bool {
	_, hasNext := WanshouStageAfter(id)
	return WanshouStageIndex(id) >= 0 && !hasNext
}

// NormalizeWanshou 清理旧档/异常任务状态。任务表未加载时跳过（单测/早期启动）。
func NormalizeWanshou(st *PlayerState) {
	if st == nil || wanshouData == nil {
		return
	}
	if st.WanshouQuestID != "" {
		if _, ok := WanshouStageByID(st.WanshouQuestID); !ok {
			log.Printf("wanshou: uid=%d 清理非法任务 id=%q", st.UID, st.WanshouQuestID)
			st.WanshouQuestID = ""
			st.WanshouKills = 0
		}
	}
	if need := WanshouQuestKillNeed(); need > 0 && st.WanshouKills > need {
		st.WanshouKills = need
	}
	if st.WanshouQuestID == "" {
		st.WanshouKills = 0
	}
}

// WanshouActive 返回是否处于万兽鼎任务进行中。
func WanshouActive(st *PlayerState) bool {
	return st != nil && st.WanshouQuestID != ""
}

// WanshouKillReady 返回当前任务是否已满足击杀需求。
func WanshouKillReady(st *PlayerState) bool {
	if !WanshouActive(st) {
		return false
	}
	need := WanshouQuestKillNeed()
	return need > 0 && st.WanshouKills >= need
}

// WanshouRewardExp 计算交付时给目标灵兽的经验。
// 客户端无明文数值；按当前升级门槛的 1/10，钳 5000–500000。
// 满级（门槛 0）按 5000 保底，由调用方转存灵葫。
func WanshouRewardExp(s *SummonInstance) uint32 {
	if s == nil {
		return 0
	}
	// 满级没有下一级门槛（表内 120 项是 119→120 的门槛），按保底处理。
	if s.Grade >= summonpkg.SummonGradeMax {
		return wanshouExpMin
	}
	raw := uint64(summonpkg.SummonNextExp(s.Grade)) / wanshouExpDivisor
	if raw < uint64(wanshouExpMin) {
		raw = uint64(wanshouExpMin)
	}
	if raw > uint64(wanshouExpMax) {
		raw = uint64(wanshouExpMax)
	}
	return uint32(raw)
}

// wanshouRewardTarget 选择任务奖励的灵兽：万兽鼎中优先，参战灵兽兜底。
// 只读，不清理失效 id；交付成功由调用方按需处理。
func wanshouRewardTarget(st *PlayerState) *SummonInstance {
	if st == nil {
		return nil
	}
	if s := findSummonByID(st, st.TrainSummonID); s != nil {
		return s
	}
	if s := findSummonByID(st, st.FightSummonID); s != nil {
		return s
	}
	return nil
}

func loadWanshouQuestFromFS(fsys fs.FS) (*WanshouQuestData, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/wanshou_quest.json")
	if err != nil {
		return nil, fmt.Errorf("读 wanshou_quest.json: %w", err)
	}
	var d WanshouQuestData
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 wanshou_quest.json: %w", err)
	}
	if d.NPCID <= 0 {
		return nil, fmt.Errorf("npc_id 必须 > 0")
	}
	if d.LevelMin == 0 {
		return nil, fmt.Errorf("level_min 必须 > 0")
	}
	if d.KillNeed == 0 {
		return nil, fmt.Errorf("kill_need 必须 > 0")
	}
	if len(d.Stages) != 4 {
		return nil, fmt.Errorf("stages 必须 4 个，实得 %d", len(d.Stages))
	}
	npcData, err := LoadNPCData()
	if err != nil {
		return nil, fmt.Errorf("校验 wanshou_quest 需要 npcs.json: %w", err)
	}
	seen := map[string]bool{}
	for i, s := range d.Stages {
		if s.ID == "" {
			return nil, fmt.Errorf("stages[%d] id 为空", i)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("stages[%d] id 重复: %s", i, s.ID)
		}
		seen[s.ID] = true
		if s.Monster == "" {
			return nil, fmt.Errorf("stages[%d] monster 为空", i)
		}
		if s.Desc == "" {
			return nil, fmt.Errorf("stages[%d] desc 为空", i)
		}
		n, ok := npcData.NPCByID(s.NPCID)
		if !ok {
			return nil, fmt.Errorf("stages[%d] npc_id=%d 在 npcs.json 不存在", i, s.NPCID)
		}
		if n.Name != s.Monster {
			return nil, fmt.Errorf("stages[%d] npc_id=%d 名字=%q，期望 %q", i, s.NPCID, n.Name, s.Monster)
		}
	}
	return &d, nil
}
