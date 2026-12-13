package fs2server

import (
	"log"
	"strconv"
	"strings"
)

// quest_runtime.go —— 任务槽（P0，2026-12-13）。
//
// 设计：Quests 是任务状态的唯一权威（id → QuestRuntime），支持主线/支线/日常
// 多条任务并行；ActiveQuestID 降级为「主线指针镜像」，只为旧代码与旧存档兼容。
//
// 存档：msgpack 按字段名编码，Quests 是新字段，老档读出来是 nil，由
// MigrateQuestState 从旧字段（ActiveQuestID/QuestStepIndex/QuestProgress/
// QuestDoneFlags/QuestID）一次性搬过来，幂等。
//
// 进度键沿用旧约定，避免事件钩子口径分裂：
//   - fight：key = 任务 id
//   - collect：key = 任务 id + "__" + 物品 cType
//   - 其它步骤：用 done 位（Done[stepIndex]）
type QuestRuntime struct {
	ID       string
	Step     int32
	Progress map[string]int32
	Done     map[int32]bool
	Accepted int64 // 接取时刻（unix 秒）
	Deadline int64 // 限时任务的截止时刻，0 = 不限时
	Round    int32 // 已完成轮次（once 类任务用 1 表示已消耗）
}

// NewQuestRuntime 建一条空的运行时（表已初始化，可直接写）。
func NewQuestRuntime(id string, now int64) *QuestRuntime {
	return &QuestRuntime{
		ID:       id,
		Progress: map[string]int32{},
		Done:     map[int32]bool{},
		Accepted: now,
	}
}

// QuestSlot 返回进行中的任务槽，没有则 nil。
func (st *PlayerState) QuestSlot(id string) *QuestRuntime {
	if st == nil || id == "" || st.Quests == nil {
		return nil
	}
	return st.Quests[id]
}

// EnsureQuestSlot 取槽，没有就建一条（表惰性初始化）。
func (st *PlayerState) EnsureQuestSlot(id string, now int64) *QuestRuntime {
	if st == nil || id == "" {
		return nil
	}
	if st.Quests == nil {
		st.Quests = map[string]*QuestRuntime{}
	}
	if rt, ok := st.Quests[id]; ok && rt != nil {
		if rt.Progress == nil {
			rt.Progress = map[string]int32{}
		}
		if rt.Done == nil {
			rt.Done = map[int32]bool{}
		}
		return rt
	}
	rt := NewQuestRuntime(id, now)
	// 主线第一次建槽时继承镜像步号（老档/测试里只有 QuestStepIndex 的情况）。
	if id == st.ActiveQuestID {
		rt.Step = st.QuestStepIndex
	}
	st.Quests[id] = rt
	return rt
}

// QuestStepOf 返回任务当前步骤下标。无槽时回落主线镜像（兼容未迁移的老档
// 与测试里直接构造的 PlayerState）。
func (st *PlayerState) QuestStepOf(id string) int32 {
	if rt := st.QuestSlot(id); rt != nil {
		return rt.Step
	}
	if id != "" && id == st.ActiveQuestID {
		return st.QuestStepIndex
	}
	return 0
}

// SetQuestStep 写任务步号（必要时建槽），并同步主线镜像字段。
func (st *PlayerState) SetQuestStep(id string, step int32) {
	if rt := st.EnsureQuestSlot(id, 0); rt != nil {
		rt.Step = step
	}
	if id != "" && id == st.ActiveQuestID {
		st.QuestStepIndex = step
	}
}

// QuestStepIsDone 判断任务第 i 步是否已完成。
// 无槽时回落旧 doneFlag（未迁移的老任务仍能被正确判定）。
func (st *PlayerState) QuestStepIsDone(id string, i int32) bool {
	if rt := st.QuestSlot(id); rt != nil {
		return rt.Done[i]
	}
	return st.QuestDoneFlags[id+"__"+itoaI(int(i))]
}

// MarkQuestStepDone 标记任务第 i 步完成（同时写旧 doneFlag，保持旧读方不回归）。
func (st *PlayerState) MarkQuestStepDone(id string, i int32) {
	if rt := st.QuestSlot(id); rt != nil {
		rt.Done[i] = true
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	st.QuestDoneFlags[id+"__"+itoaI(int(i))] = true
}

// QuestCount 读任务进度计数（无槽时回落旧 QuestProgress）。
func (st *PlayerState) QuestCount(id, key string) int32 {
	if rt := st.QuestSlot(id); rt != nil {
		return rt.Progress[key]
	}
	return st.QuestProgress[key]
}

// AddQuestCount 累加任务进度计数并返回累加后的值（负数结果钳到 0）。
// 同时写旧 QuestProgress，保持旧读方（老客户端面板/旧脚本逻辑）不回归。
func (st *PlayerState) AddQuestCount(id, key string, delta int32) int32 {
	rt := st.EnsureQuestSlot(id, 0)
	if rt == nil {
		return 0
	}
	next := rt.Progress[key] + delta
	if next < 0 {
		next = 0
	}
	rt.Progress[key] = next
	if st.QuestProgress == nil {
		st.QuestProgress = map[string]int32{}
	}
	st.QuestProgress[key] = next
	return next
}

// SetMainQuest 把任务设为主线当前任务：建一条干净槽（清掉该任务残留的
// progress/Done），写 ActiveQuestID 镜像并把步号归零。
func (st *PlayerState) SetMainQuest(id string, now int64) {
	if st == nil || id == "" {
		return
	}
	if st.Quests == nil {
		st.Quests = map[string]*QuestRuntime{}
	}
	st.Quests[id] = NewQuestRuntime(id, now)
	// 旧字段里的残留一并清掉（progress 键 = id 或 id+"__..."）。
	prefix := id + "__"
	for k := range st.QuestProgress {
		if k == id || strings.HasPrefix(k, prefix) {
			delete(st.QuestProgress, k)
		}
	}
	purgeQuestDoneFlags(st, id)
	st.ActiveQuestID = id
	st.QuestStepIndex = 0
}

// ClearMainQuest 交完/放弃主线：删槽并清镜像（完成时刻留在 QuestLog）。
func (st *PlayerState) ClearMainQuest() {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	delete(st.Quests, st.ActiveQuestID)
	st.ActiveQuestID = ""
	st.QuestStepIndex = 0
}

// RemoveQuestSlot 删掉一条任务槽（非主线任务交付/放弃时用；主线镜像不动）。
func (st *PlayerState) RemoveQuestSlot(id string) {
	if st == nil || id == "" || st.Quests == nil {
		return
	}
	delete(st.Quests, id)
}

// MigrateQuestState 把老档的单任务字段搬进 Quests（幂等，只搬一次）。
//
// 搬运规则：
//   - ActiveQuestID 有值 → 按 QuestStepIndex / QuestProgress / QuestDoneFlags 建槽；
//   - 进度键只搬本任务的（k == id 或前缀 id+"__"），done 键解析 id+"__N" 的 N；
//   - QuestID（旧通用槽）与 ActiveQuestID 不同时，另建一条 Step=0 的空槽，
//     这类多半是 P0 之前「假兜底」留下的任务，供玩家放弃；
//   - 旧字段值不改（保留给旧读方与回滚）。
func MigrateQuestState(st *PlayerState, now int64) {
	if st == nil || st.QuestMigrated {
		return
	}
	if st.Quests == nil {
		st.Quests = map[string]*QuestRuntime{}
	}
	if st.QuestLog == nil {
		st.QuestLog = map[string]int64{}
	}
	migrateOne := func(id string, step int32) {
		if id == "" {
			return
		}
		if rt, ok := st.Quests[id]; ok && rt != nil {
			return
		}
		rt := NewQuestRuntime(id, now)
		rt.Step = step
		prefix := id + "__"
		for k, v := range st.QuestProgress {
			if k == id || strings.HasPrefix(k, prefix) {
				rt.Progress[k] = v
			}
		}
		for k := range st.QuestDoneFlags {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if n, err := strconv.Atoi(strings.TrimPrefix(k, prefix)); err == nil && n >= 0 {
				rt.Done[int32(n)] = true
			}
		}
		st.Quests[id] = rt
	}
	migrateOne(st.ActiveQuestID, st.QuestStepIndex)
	if st.QuestID != "" && st.QuestID != st.ActiveQuestID {
		if _, known := QuestByID(st.QuestID); !known {
			log.Printf("quest_migrate: uid=%d 旧任务 %q 未配置，建空槽供玩家放弃", st.UID, st.QuestID)
		}
		migrateOne(st.QuestID, 0)
	}
	st.QuestMigrated = true
}
