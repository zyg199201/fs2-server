# 任务系统 P0：引擎多槽化与协议补齐 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把主线任务状态从单字段改成按任务分槽，补齐放弃/寻路/奖励面板/歌词四类协议，删掉「接了永远完不成」的假兜底，让现有 110 条已实现任务都能正确显示、可放弃、可寻路。

**Architecture:** 新增 `Quests map[string]*QuestRuntime` 作为任务状态的唯一权威，`ActiveQuestID` 降级为主线指针镜像（旧字段保留读兼容）；事件钩子改为遍历所有槽；协议层新增四个 handler，`refreshQuestTrack` 的 471 下发改为白名单控制。

**Tech Stack:** Go 1.26（module `fs2server`）、msgpack/v5 存档、包内白盒测试（`*_internal_test.go`，`package fs2server`）。

**Spec:** `fs2_server/docs/superpowers/specs/2026-12-13-quest-system-full-design.md`

## Global Constraints

- 测试命令统一 `go test ./ -run <TestName> -v`，工作目录 `E:\封神2\fs2_server`。
- 存档是 msgpack **按字段名**编码：新增字段必须零值可用；旧字段 `QuestID` / `ActiveQuestID` / `QuestStepIndex` / `QuestProgress` / `QuestDoneFlags` 保留，但 P0 之后只有 `ActiveQuestID` 继续写（作镜像），其余冻结。
- 启动期强校验保持：`MustLoadQuestConfig()` 失败即 panic，禁止放宽 `validateStep`。
- 471 (`BuildMissionInfo`) 只允许对 `client_known=false` 的任务下发；`client_known=true` 的任务绝不发 471。
- 主线任务不可放弃：`cancelable=false`（缺省）或任务名含「主线」。
- 跨天/跨周判定用 `activityCST`（北京时间），不引入新时区。
- 不改客户端、不改 `rpc.cfg`；协议字段顺序以 `_offline/exported/game/net/*.lua.dec` 的函数签名为准。
- P0 不改任务内容（51 条配置的等级/奖励仍是占位值，P1 修正），只保证引擎与协议正确。

## Review Focus

- **老档（P0 上线前建的号）**：`ActiveQuestID` + `QuestStepIndex` 有值、`Quests` 为空。迁移后步号与进度必须一致，不能回退或清零。（Task 1 / Task 2）
- **未接入的任务 id**（`cg_*` / `zj_*` / `hd_*`）：玩家点「接受」必须被明确拒绝、状态零变更，不能像现在这样写进 `QuestID` 后卡死。（Task 6）
- **同一 NPC 既是接任务人又是交任务人**：进行中只出「完成」，不出「接受」。（Task 3 回归）
- **连续两次 489**：不得重复发奖励、不得重复写 `CompletedQuests`。（Task 4）
- **同一步骤事件重复触发**（连续两场胜利、同物品一次 +N）：计数不越界、不重复推进 step。（Task 5）
- **主线与支线并行**：一侧推进不能改动另一侧的 step/进度。（Task 5）

---

### Task 1: 任务槽类型与老档迁移

**Files:**
- Create: `quest_runtime.go`
- Modify: `state.go`（在 `QuestDoneFlags` 之后加三个字段）
- Test: `quest_runtime_internal_test.go`

**Interfaces:**
- Produces:
  - `type QuestRuntime struct { ID string; Step int32; Progress map[string]int32; Done map[int32]bool; Accepted int64; Deadline int64; Round int32 }`
  - `func NewQuestRuntime(id string, now int64) *QuestRuntime`
  - `func (st *PlayerState) QuestSlot(id string) *QuestRuntime`（无则 nil）
  - `func (st *PlayerState) EnsureQuestSlot(id string, now int64) *QuestRuntime`
  - `func (st *PlayerState) QuestStepOf(id string) int32`
  - `func (st *PlayerState) QuestStepIsDone(id string, i int32) bool`
  - `func (st *PlayerState) MarkQuestStepDone(id string, i int32)`
  - `func (st *PlayerState) QuestCount(id, key string) int32`
  - `func (st *PlayerState) AddQuestCount(id, key string, delta int32) int32`
  - `func MigrateQuestState(st *PlayerState, now int64)`
- 新增 `PlayerState` 字段：`Quests map[string]*QuestRuntime`、`QuestLog map[string]int64`、`QuestMigrated bool`

- [ ] **Step 1: 写失败测试**

```go
func TestMigrateQuestStateFromLegacy(t *testing.T) {
	st := &PlayerState{
		ActiveQuestID:  "jq_newM015",
		QuestStepIndex: 2,
		QuestProgress:  map[string]int32{"jq_newM015": 2, "jq_newM015__RW01": 1},
		QuestDoneFlags: map[string]bool{"jq_newM015__0": true, "jq_newM015__1": true},
	}
	MigrateQuestState(st, 1700000000)
	rt := st.QuestSlot("jq_newM015")
	if rt == nil {
		t.Fatal("迁移后应该有条目")
	}
	if rt.Step != 2 || rt.Progress["jq_newM015"] != 2 || rt.Progress["jq_newM015__RW01"] != 1 {
		t.Fatalf("步号/进度不一致: %+v", rt)
	}
	if !rt.Done[0] || !rt.Done[1] || rt.Done[2] {
		t.Fatalf("done 位不一致: %+v", rt.Done)
	}
	if !st.QuestMigrated {
		t.Fatal("应标记 QuestMigrated")
	}
	MigrateQuestState(st, 1700000099)
	if got := st.QuestSlot("jq_newM015").Accepted; got != 1700000000 {
		t.Fatalf("重复迁移不应覆盖 Accepted: %d", got)
	}
}

func TestAddQuestCountStopsAtZero(t *testing.T) {
	st := &PlayerState{}
	rt := st.EnsureQuestSlot("cg_xM001", 1)
	if rt == nil {
		t.Fatal("EnsureQuestSlot 应建槽")
	}
	st.AddQuestCount("cg_xM001", "k", 3)
	if got := st.AddQuestCount("cg_xM001", "k", -5); got != 0 {
		t.Fatalf("计数不应为负: %d", got)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run 'TestMigrateQuestStateFromLegacy|TestAddQuestCountStopsAtZero' -v`
Expected: FAIL，`undefined: MigrateQuestState`

- [ ] **Step 3: 实现**

`quest_runtime.go` 里按 Interfaces 实现。迁移规则：

1. `Quests`/`QuestLog` 为 nil 时建表；
2. `QuestMigrated` 为 true 直接返回（幂等）；
3. `ActiveQuestID != "" && QuestSlot(ActiveQuestID)==nil` → 建槽，`Step=QuestStepIndex`，`Progress` 拷 `QuestProgress` 中以 `id` 或 `id+"__"` 开头的键（其他任务的键不拷），`Done` 从 `QuestDoneFlags` 的 `id+"__"+N` 解析出 N；
4. `QuestID != "" && QuestID != ActiveQuestID && QuestSlot(QuestID)==nil` → 建一条 `Step:0` 的空槽并 `log.Printf` 一条 warn（P0 之前的假任务，玩家可放弃）；
5. 置 `QuestMigrated = true`；**不改**旧字段的值。

`AddQuestCount` 负数结果钳到 0。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestMigrateQuestStateFromLegacy|TestAddQuestCountStopsAtZero' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_runtime.go fs2_server/quest_runtime_internal_test.go fs2_server/state.go
git commit -m "quest: 任务槽类型与老档迁移"
```

---

### Task 2: NormalizeQuest 接入迁移，CurrentQuest 读槽

**Files:**
- Modify: `quest_engine.go`（`NormalizeQuest`、`CurrentQuest`）
- Test: `quest_runtime_internal_test.go`

**Interfaces:**
- Consumes: Task 1 的 `MigrateQuestState` / `QuestSlot` / `EnsureQuestSlot`
- Produces: `CurrentQuest(st *PlayerState) (*QuestConfig, int32, bool)` 语义不变，内部改为读槽

- [ ] **Step 1: 写失败测试**

```go
func TestNormalizeQuestMigratesLegacySlot(t *testing.T) {
	setupQuestTest(t)
	st := &PlayerState{
		Level: 20, JIngjie: 3,
		ActiveQuestID:  "jq_newM015",
		QuestStepIndex: 1,
		QuestProgress:  map[string]int32{"jq_newM015": 0},
		QuestDoneFlags: map[string]bool{"jq_newM015__0": true},
	}
	NormalizeQuest(st)
	if st.QuestSlot("jq_newM015") == nil {
		t.Fatal("NormalizeQuest 应触发迁移")
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || q.ID != "jq_newM015" || idx != 1 {
		t.Fatalf("CurrentQuest 应读槽: ok=%v id=%q idx=%d", ok, qID(q), idx)
	}
}

func qID(q *QuestConfig) string {
	if q == nil {
		return ""
	}
	return q.ID
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestNormalizeQuestMigratesLegacySlot -v`
Expected: FAIL（`QuestSlot` 为 nil）

- [ ] **Step 3: 实现**

`NormalizeQuest` 开头调 `MigrateQuestState(st, time.Now().Unix())`（需要 `import "time"`），然后：

- 保留原有惰性建表（`QuestProgress`/`QuestDoneFlags`/`CompletedQuests`）；
- `ActiveQuestID` 不为空但配置里找不到 → 删槽 + 清镜像 + `QuestStepIndex=0`（沿用现有行为）；
- 步号越界 → 槽 `Step=0`；
- 「跳过已 done 的 step」逻辑改为读写槽的 `Done`（`QuestStepIsDone`），并把结果写回 `rt.Step` 与 `st.QuestStepIndex`（镜像）。

`CurrentQuest` 改为：`rt := st.QuestSlot(st.ActiveQuestID)`，返回 `rt.Step`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestNormalizeQuest' -v`
Expected: PASS（含 `TestNormalizeQuestClearBadActive` 不回归）

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_engine.go fs2_server/quest_runtime_internal_test.go
git commit -m "quest: NormalizeQuest 接入槽迁移"
```

---

### Task 3: 接取写槽（AcceptQuest）

**Files:**
- Modify: `quest_handler.go`（`AcceptQuest`）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Consumes: Task 1 的槽访问器
- Produces: `func (st *PlayerState) SetMainQuest(id string, now int64)`（建槽 + 写 `ActiveQuestID` 镜像 + `QuestStepIndex=0`）

- [ ] **Step 1: 写失败测试**

```go
func TestAcceptQuestWritesSlot(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 1, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 1, State: st}
	NormalizeQuest(st)

	srv.AcceptQuest(sess, "jq_newM015")

	rt := st.QuestSlot("jq_newM015")
	if rt == nil {
		t.Fatal("接取后应有槽")
	}
	if st.ActiveQuestID != "jq_newM015" || st.QuestStepIndex != 1 {
		t.Fatalf("镜像不一致: active=%q step=%d", st.ActiveQuestID, st.QuestStepIndex)
	}
	if !rt.Done[0] || rt.Step != 1 {
		t.Fatalf("talk_npc 首步应自动完成并推进: %+v", rt)
	}
	if !hasPID(drainFrames(ch, 50*time.Millisecond), 467) {
		t.Fatal("应下发 467 入栏")
	}
}
```

`hasPID` 写成测试辅助（放同文件）：遍历 `payloadPID`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestAcceptQuestWritesSlot -v`
Expected: FAIL（槽为 nil）

- [ ] **Step 3: 实现**

`AcceptQuest` 保留门禁（`ActiveQuestID` 空、`IsQuestUnlocked`），状态写入改为 `st.SetMainQuest(taskID, time.Now().Unix())`，再 `EnsureQuestSlot` 后按原逻辑：首步 `talk_npc` → `MarkQuestStepDone(id,0)` 且 `rt.Step=1`（同时写 `st.QuestStepIndex` 镜像）。删除对 `QuestProgress` / `QuestDoneFlags` 的写入。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestAcceptQuest' -v`
Expected: PASS

- [ ] **Step 5: 回归：同 NPC 接/交并存**

Run: `go test ./ -run 'TestMatchNPC|TestQuestEngine' -v`
Expected: PASS（`questEngine_internal_test` 里的菜单用例不回归）

- [ ] **Step 6: 提交**

```bash
git add fs2_server/quest_handler.go fs2_server/quest_slots_internal_test.go
git commit -m "quest: 接取改为任务槽"
```

---

### Task 4: 交付写槽 + 完成记录 + 自动下一环（幂等）

**Files:**
- Modify: `quest_handler.go`（`FinishQuest`、`autoAcceptNextQuest`、`QuestAutoAcceptAfterNewbie`）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Produces: `func (st *PlayerState) ClearMainQuest()`、`QuestLog map[string]int64` 写入 `unix` 秒

- [ ] **Step 1: 写失败测试**

```go
func TestFinishQuestIsIdempotent(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 2, Level: 20, JIngjie: 3, Exp: 0}
	sess.actor = &PlayerActor{UID: 2, State: st}
	NormalizeQuest(st)

	srv.AcceptQuest(sess, "jq_newM015")
	rt := st.QuestSlot("jq_newM015")
	rt.Step = 2
	st.MarkQuestStepDone("jq_newM015", 1)
	st.MarkQuestStepDone("jq_newM015", 2)
	expBefore := st.Exp

	srv.FinishQuest(sess, "jq_newM015")
	expOnce := st.Exp
	if expOnce <= expBefore {
		t.Fatalf("应交任务发经验: %d -> %d", expBefore, expOnce)
	}
	if !st.CompletedQuests["jq_newM015"] {
		t.Fatal("应写 CompletedQuests")
	}
	if st.QuestLog["jq_newM015"] == 0 {
		t.Fatal("应写 QuestLog 完成时间")
	}
	if st.ActiveQuestID != "jq_newM017" {
		t.Fatalf("应自动接下一环，实得 %q", st.ActiveQuestID)
	}

	srv.FinishQuest(sess, "jq_newM015")
	if st.Exp != expOnce {
		t.Fatalf("重复交付不得再发奖励: %d -> %d", expOnce, st.Exp)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestFinishQuestIsIdempotent -v`
Expected: FAIL（`QuestLog` 未写 / 重复交付仍进发奖分支）

- [ ] **Step 3: 实现**

`FinishQuest` 开头加门禁：`st.QuestSlot(taskID) == nil` → `tipQuest("这不是你当前进行的任务。")` 并 return（这条同时挡住重复交付）。其余改为：最后一步 `talk_npc` → `MarkQuestStepDone(taskID,last)`；`IsQuestComplete` 判断改用槽；完成后写 `CompletedQuests` + `QuestLog[taskID]=now`，`ClearMainQuest()`，发 470 + 469，再走自动下一环（`SetMainQuest(next)` + 首步 talk 处理）。

`autoAcceptNextQuest` / `QuestAutoAcceptAfterNewbie` 里的状态写入一并换成槽访问器。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestFinishQuest|TestQuestAutoAccept' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_handler.go fs2_server/quest_slots_internal_test.go
git commit -m "quest: 交付写槽并防重复结算"
```

---

### Task 5: 事件钩子遍历所有槽

**Files:**
- Modify: `quest_hooks.go`（`QuestOnFightWin` / `QuestOnSceneEnter` / `QuestOnMove` / `QuestOnItemGain` / `advanceQuestStep`）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Produces: `func (s *Server) questSlotsMatching(st *PlayerState, match func(q *QuestConfig, step QuestStepCfg) bool) []string`（按 id 字典序返回，保证测试稳定）

- [ ] **Step 1: 写失败测试**

```go
func TestHooksAdvanceAllSlots(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 3, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 3, State: st}
	NormalizeQuest(st)

	// 主线（fight 第 1 步）+ 支线（同怪 fight 第 0 步）并行。
	srv.AcceptQuest(sess, "jq_newM015")
	side := NewQuestRuntime("cg_testM001", 1)
	side.Step = 0
	st.Quests["cg_testM001"] = side
	registerTestQuest(t, "cg_testM001", `{"id":"cg_testM001","name":"测试支线","steps":[{"kind":"fight","enemy_id":"shiguan","enemy_count":1}]}`)

	srv.QuestOnFightWin(st, "shiguan", 1)

	if !st.QuestStepIsDone("cg_testM001", 0) {
		t.Fatal("支线 fight 步应完成")
	}
	if st.QuestCount("jq_newM015", "jq_newM015") == 0 && !st.QuestStepIsDone("jq_newM015", 1) {
		t.Fatal("主线 fight 步也应推进")
	}
	if st.QuestStepOf("jq_newM015") != 1 && st.QuestStepOf("jq_newM015") != 2 {
		t.Fatalf("主线步号异常: %d", st.QuestStepOf("jq_newM015"))
	}
}
```

`registerTestQuest` 是测试辅助：往 `questFile.byID` 里插一条配置（同文件实现，直接操作包内变量）。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestHooksAdvanceAllSlots -v`
Expected: FAIL（支线槽不推进）

- [ ] **Step 3: 实现**

每个钩子改成：遍历 `questSlotsMatching(st, ...)`，命中则按槽推进（`AddQuestCount` / `MarkQuestStepDone` / `rt.Step++`）。`advanceQuestStep` 改成 `advanceQuestSlot(st, id)`，只在 id 是当前主线时同步 `st.QuestStepIndex` 镜像。

`QuestOnFightWin` 签名保持不变；内部对每个命中槽都推进，主线槽推进后仍调 `refreshQuestTrack`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestHooks|TestQuestOn|TestQuestTravel|TestQuestCollect' -v`
Expected: PASS（含已有 travel/collect 测试）

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_hooks.go fs2_server/quest_slots_internal_test.go
git commit -m "quest: 钩子按任务槽推进"
```

---

### Task 6: 删掉假兜底

**Files:**
- Modify: `quest.go`（`HandleAcceptMission` 尾部、`HandleFinishMission` 尾部）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Consumes: 无
- 行为：未配置的任务 id → `tipQuest("该任务暂未开放。")`，状态零变更

- [ ] **Step 1: 写失败测试**

```go
func TestAcceptUnimplementedQuestIsRejected(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 4, Level: 20}
	sess.actor = &PlayerActor{UID: 4, State: st}

	srv.HandleAcceptMission(sess, acceptPayload("cg_ncjsM0045"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestID != "" {
		t.Fatalf("不得写入假任务 QuestID: %q", st.QuestID)
	}
	if st.QuestSlot("cg_ncjsM0045") != nil {
		t.Fatal("不得建槽")
	}
	if hasPID(frames, 467) {
		t.Fatal("不得下发 467")
	}
}
```

`acceptPayload(id)`：`append(u32LE(488), strLE(id)...)` 再补 `i32LE(0)`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestAcceptUnimplementedQuestIsRejected -v`
Expected: FAIL（现在会写 `QuestID` 并发 467）

- [ ] **Step 3: 实现**

`HandleAcceptMission`：删除末尾 `st.QuestID = taskID` 与「到安阳各处走走」分支，改为 `s.tipQuest(sess, "该任务暂未开放。")` 后 return。保留斩妖 / 万兽鼎 / 护送 / `jq_new` 分派。

`HandleFinishMission`：非护送、非万兽鼎、非斩妖、非 `jq_new` 的 id → 同样 tip 后 return，不再回 470/469。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestAcceptUnimplementedQuest|TestZhanmo|TestWanshou|TestEscort' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest.go fs2_server/quest_slots_internal_test.go
git commit -m "quest: 移除假任务兜底"
```

---

### Task 7: 471 白名单

**Files:**
- Modify: `quest_config.go`（`QuestConfig` 加 `ClientKnown bool \`json:"client_known,omitempty"\``）
- Modify: `quest_handler.go`（`refreshQuestTrack`）
- Modify: `embed/data/quest_config.json`（51 条补 `"client_known": true`）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Produces: `func questNeedsMissionInfo(q *QuestConfig) bool`（= `!q.ClientKnown`）

- [ ] **Step 1: 写失败测试**

```go
func TestRefreshTrackSkipsMissionInfoForKnownQuest(t *testing.T) {
	setupQuestTest(t) // 测试配置里 jq_newM015 默认 client_known=false
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 5, Level: 20, JIngjie: 3, SceneID: 1002, PosX: 10, PosY: 10}
	sess.actor = &PlayerActor{UID: 5, State: st}
	NormalizeQuest(st)
	srv.AcceptQuest(sess, "jq_newM015")
	drainFrames(ch, 50*time.Millisecond)

	q, _ := QuestByID("jq_newM015")
	q.ClientKnown = true
	srv.refreshQuestTrack(sess, st)
	frames := drainFrames(ch, 50*time.Millisecond)

	if hasPID(frames, 471) {
		t.Fatal("client_known=true 时不得发 471")
	}
	if !hasPID(frames, 482) {
		t.Fatal("仍应发 482 追踪")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestRefreshTrackSkipsMissionInfoForKnownQuest -v`
Expected: FAIL（无条件发 471）

- [ ] **Step 3: 实现**

`refreshQuestTrack` 里把 471 包进 `if questNeedsMissionInfo(q) { ... }`，且类别/背景从配置取（新增 `QuestConfig.Category string`、`Background string`，缺省回退 `q.Name` / `""`）。测试配置补 `"client_known":false` 不需要，零值即 false。

`quest_config.json` 51 条统一补 `"client_known": true`（客户端表里有这些 id 的名字），用一次性脚本或手工批量替换，`grep -c client_known` 应为 51。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestRefreshTrack' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_config.go fs2_server/quest_handler.go fs2_server/embed/data/quest_config.json fs2_server/quest_slots_internal_test.go
git commit -m "quest: 471 按 client_known 白名单下发"
```

---

### Task 8: 奖励按配置发放（含金钱）

**Files:**
- Modify: `quest_handler.go`（`grantQuestReward`）
- Test: `quest_slots_internal_test.go`

**Interfaces:**
- Consumes: `QuestReward{Exp, Money, Items}`
- 产出：`st.Cash += uint64(q.Reward.Money)`；经验走 `GrantExp(sess, uint32(...))`；物品走 `s.ItemRewardFn(sess.actor, id, 1)`

- [ ] **Step 1: 写失败测试**

```go
func TestQuestRewardGrantsCashAndExp(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 6, Level: 20, JIngjie: 3, Cash: 100, Exp: 0}
	sess.actor = &PlayerActor{UID: 6, State: st}

	q, _ := QuestByID("jq_newM015")
	srv.grantQuestReward(sess, q)

	if st.Cash != 100+uint64(q.Reward.Money) {
		t.Fatalf("金钱未到账: got %d want %d", st.Cash, 100+q.Reward.Money)
	}
	if st.Exp == 0 {
		t.Fatal("经验未到账")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestQuestRewardGrantsCashAndExp -v`
Expected: FAIL（`Cash` 未变）

- [ ] **Step 3: 实现**

`grantQuestReward` 增加金钱分支，并在函数尾 `s.SaveQuestProgress(st)` 之外的落盘由调用方负责（不改调用顺序）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run TestQuestReward -v`
Expected: PASS

- [ ] **Step 5: 51 条配置的奖励先对齐客户端表**

用一次性脚本从 `fs2_emu_dev/data/tasks.json` 把每个 id 的 `exp`/`money`/`items` 写回 `embed/data/quest_config.json`（只改这三个字段，`steps`/`level_req` 不动）。

- [ ] **Step 6: 写断言测试并跑通**

```go
func TestQuestConfigRewardsMatchClientTable(t *testing.T) {
	if _, err := LoadNPCData(); err != nil {
		t.Fatal(err)
	}
	MustLoadQuestConfig()
	for _, id := range QuestIDs() {
		q, _ := QuestByID(id)
		want, ok := clientTaskReward(t, id) // 读 fs2_emu_dev/data/tasks.json，测试内用 encoding/json
		if !ok {
			continue // 客户端表里没有的 id 跳过
		}
		if int32(q.Reward.Exp) != want.Exp {
			t.Fatalf("%s exp=%d want %d", id, q.Reward.Exp, want.Exp)
		}
	}
}
```

Run: `go test ./ -run TestQuestConfigRewardsMatchClientTable -v`
Expected: PASS

- [ ] **Step 7: 提交**

```bash
git add fs2_server/quest_handler.go fs2_server/quest_slots_internal_test.go fs2_server/embed/data/quest_config.json fs2_server/quest_reward_align_internal_test.go
git commit -m "quest: 奖励发放金钱并对齐客户端奖励表"
```

---

### Task 9: 483 放弃任务

**Files:**
- Create: `quest_cancel.go`
- Modify: `login.go`（pid 分派：`case pidCancelMission: s.HandleCancelMission(sess, payload)`）
- Test: `quest_cancel_internal_test.go`

**Interfaces:**
- Produces: `func (s *Server) HandleCancelMission(sess *session, payload []byte)`；payload `[str task_id]`（`readStrLE(payload, 4)`）
- 规则：`cancelable=false`（默认）或名字含「主线」→ 拒绝；否则删槽 + 清 old 字段 + 发 469（flag=0）
- 测试辅助：`cancelPayload(id string) []byte`（本文件内实现，`append(u32LE(483), strLE(id)...)`）

- [ ] **Step 1: 写失败测试**

```go
func TestCancelSideQuestRemovesSlot(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_testM002", `{"id":"cg_testM002","name":"测试支线","cancelable":true,"steps":[{"kind":"travel","scene":1002,"x":10,"y":10}]}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 7, Level: 20}
	sess.actor = &PlayerActor{UID: 7, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM002", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("cg_testM002"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestSlot("cg_testM002") != nil {
		t.Fatal("放弃后槽应删除")
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
}

func TestCancelMainQuestRejected(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 8, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 8, State: st}
	NormalizeQuest(st)
	srv.AcceptQuest(sess, "jq_newM015")

	srv.HandleCancelMission(sess, cancelPayload("jq_newM015"))
	if st.QuestSlot("jq_newM015") == nil {
		t.Fatal("主线不可放弃")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run 'TestCancel' -v`
Expected: FAIL，`undefined: HandleCancelMission`

- [ ] **Step 3: 实现**

`quest_cancel.go` 按上述规则实现；`QuestConfig` 加 `Cancelable bool \`json:"cancelable,omitempty"\``；主线判定 `!q.Cancelable || strings.Contains(q.Name, "主线")`。删槽时同时 `delete(st.Quests, id)`、把 `st.QuestID`/`st.ActiveQuestID` 在该 id 上清空、调 `s.SaveQuestProgress(st)`。

`login.go` 里确认 `pidCancelMission` 常量存在（没有就加 `pidCancelMission = 483`）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestCancel' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_cancel.go fs2_server/quest_cancel_internal_test.go fs2_server/login.go fs2_server/quest_config.go
git commit -m "quest: 支持放弃任务(483)"
```

---

### Task 10: 487 面板寻路

**Files:**
- Modify: `quest_cancel.go`（同文件放 `HandleTransToMissionNPC`，两个都是「任务面板发起的服务端动作」）
- Modify: `login.go`（`case pidTransToMissionNPC: s.HandleTransToMissionNPC(sess, payload)`）
- Test: `quest_cancel_internal_test.go`

**Interfaces:**
- Produces: `func (s *Server) HandleTransToMissionNPC(sess *session, payload []byte)`；payload `[str task_id][str npc_name]`
- 测试辅助：`transPayload(id, npc string) []byte`（`append(u32LE(487), append(strLE(id), strLE(npc)...)...)`）
- 行为：取该任务当前 step 目标 →
  - 目标在**当前场景**且是 `talk_npc` → 发 494 (`BuildGotoPositionReturn`) 到 NPC 坐标，再 `s.HandleClickNPC(sess, npcID)` 弹菜单；
  - 目标在**其他场景**且 step 带坐标（`travel` 或配了 `scene/x/y`）→ `s.ReenterSceneFor(uid, scene, x, y)`；
  - 无目标 → `tipQuest("任务目标暂不可寻路。")`

- [ ] **Step 1: 写失败测试**

```go
func TestTransToMissionNPCInSameScene(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_testM003", `{"id":"cg_testM003","name":"测试寻路","steps":[{"kind":"travel","scene":1002,"x":40,"y":50}]}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir(), DisableNPCPush: true})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 9, Level: 20, SceneID: 1002, PosX: 10, PosY: 10}
	sess.actor = &PlayerActor{UID: 9, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM003", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleTransToMissionNPC(sess, transPayload("cg_testM003", ""))
	frames := drainFrames(ch, 50*time.Millisecond)

	if !hasPID(frames, 494) {
		t.Fatal("同场景应回 494 位置")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestTransToMissionNPCInSameScene -v`
Expected: FAIL，`undefined: HandleTransToMissionNPC`

- [ ] **Step 3: 实现**

按上述三分支实现；NPC 坐标用 `LoadNPCData()` 的 `NPCByNameAndScene(name, scene)`（返回 NPC 里有 X/Y）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestTransToMissionNPC' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_cancel.go fs2_server/quest_cancel_internal_test.go fs2_server/login.go
git commit -m "quest: 任务面板寻路(487)"
```

---

### Task 11: 477 奖励面板 + 475 歌词

**Files:**
- Create: `quest_proto_extra.go`
- Modify: `quest_handler.go`（`FinishQuest` 末尾）
- Test: `quest_proto_extra_internal_test.go`

**Interfaces:**
- Produces:
  - `func BuildRewardPanel(taskID string) []byte` → 477 `[str task_id][i32 0]`
  - `func BuildShowLyric(word string, lastFrame int32) []byte` → 475 `[str word][i32 last_frame]`
- `QuestConfig` 加 `Lyric []string \`json:"lyric,omitempty"\``

- [ ] **Step 1: 写失败测试**

```go
func TestBuildRewardPanel(t *testing.T) {
	p := BuildRewardPanel("jq_newM015")
	if payloadPID(p) != 477 {
		t.Fatalf("pid=%d want 477", payloadPID(p))
	}
	id, _ := readStrLE(p, 4)
	if id != "jq_newM015" {
		t.Fatalf("task_id=%q", id)
	}
}

func TestBuildShowLyric(t *testing.T) {
	p := BuildShowLyric("千年之劫", 1)
	if payloadPID(p) != 475 {
		t.Fatalf("pid=%d want 475", payloadPID(p))
	}
	word, _ := readStrLE(p, 4)
	if word != "千年之劫" {
		t.Fatalf("word=%q", word)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run 'TestBuildRewardPanel|TestBuildShowLyric' -v`
Expected: FAIL，`undefined: BuildRewardPanel`

- [ ] **Step 3: 实现**

两个构造函数按 `net/task.lua.dec:154`（`rpc_client_show_reward_panel(ctx, task_id)`）与 `net/newbie.lua.dec:251`（`rpc_client_show_lyric(ctx, word, last_frame)`）的字段序实现。`FinishQuest` 在 470 之后发 477；若 `q.Lyric` 非空，取第一行发 475（`lastFrame=1`）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestBuildReward|TestBuildShowLyric|TestFinishQuest' -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add fs2_server/quest_proto_extra.go fs2_server/quest_proto_extra_internal_test.go fs2_server/quest_handler.go
git commit -m "quest: 奖励面板与歌词下发"
```

---

### Task 12: 主线 51 环串跑回归

**Files:**
- Test: `quest_chain_internal_test.go`

**Interfaces:**
- Consumes: 真实 `embed/data/quest_config.json` 与 `embed/data/npcs.json`
- 断言：链头唯一、链连续（每个 `next` 存在）、串跑 51 环全部可达、`CompletedQuests` 计数等于节点数

- [ ] **Step 1: 写失败测试**

```go
func TestMainQuestChainPlayable(t *testing.T) {
	if _, err := LoadNPCData(); err != nil {
		t.Fatalf("LoadNPCData: %v", err)
	}
	MustLoadQuestConfig()

	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 10, Level: 60, JIngjie: 9, Cash: 0}
	sess.actor = &PlayerActor{UID: 10, State: st}
	NormalizeQuest(st)

	heads := 0
	for _, id := range QuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			heads++
		}
	}
	if heads != 1 {
		t.Fatalf("链头应唯一，实得 %d", heads)
	}

	cur := ""
	for _, id := range QuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			cur = id
			break
		}
	}
	steps := 0
	for cur != "" {
		q, _ := QuestByID(cur)
		st.Level = uint32(max32(int32(q.LevelReq), 1)) + 20
		srv.AcceptQuest(sess, cur)
		if st.ActiveQuestID != cur {
			t.Fatalf("接取失败: %s", cur)
		}
		rt := st.QuestSlot(cur)
		for i := range q.Steps {
			st.MarkQuestStepDone(cur, int32(i))
		}
		rt.Step = int32(len(q.Steps) - 1)
		srv.FinishQuest(sess, cur)
		if !st.CompletedQuests[cur] {
			t.Fatalf("交付失败: %s", cur)
		}
		cur = q.Next
		steps++
		if steps > 200 {
			t.Fatal("链条疑似成环")
		}
	}
	if steps != len(QuestIDs()) {
		t.Fatalf("串跑节点数 %d != 配置节点数 %d", steps, len(QuestIDs()))
	}
}
```

`max32` 写成本文件的小辅助。

- [ ] **Step 2: 跑测试确认失败或暴露断链**

Run: `go test ./ -run TestMainQuestChainPlayable -v`
Expected: 首次运行会暴露真实配置问题（M022–M026 缺失导致链断、`level_req` 全 1 导致自动接环异常等），把失败原因记进提交信息

- [ ] **Step 3: 修到通过（只动 P0 允许的范围）**

允许改：`quest_config.json` 的 `prev/next` 断点补成 null 或接上（不改内容参数）；`AcceptQuest`/`FinishQuest` 的链推进逻辑。
不允许改：任务的等级/奖励数值（P1 处理）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run TestMainQuestChainPlayable -v`
Expected: PASS

- [ ] **Step 5: 全包回归**

Run: `go test ./ -count=1`
Expected: 全绿；如有既有用例因「删假兜底」失败，按新语义更新该用例并在提交信息里说明

- [ ] **Step 6: 提交**

```bash
git add fs2_server/quest_chain_internal_test.go fs2_server/embed/data/quest_config.json fs2_server/quest_handler.go
git commit -m "quest: 主线链路串跑回归"
```

---

## 后续计划（不在本计划范围）

P0 完成后的三份计划按同格式另写：P1 主线 323 节点全通（含 `cmd/questgen` 与回放脚本）、P2 日常循环 25 条 + 斩妖等级档、P3 支线/活动/副本。分批划分与验收见 spec §6。

---

## 执行记录（2026-12-13 完成）

P0 全部 12 个任务已按 TDD 落地，提交串：

| 提交 | 内容 |
| --- | --- |
| d4e4268 | 任务槽 QuestRuntime 与老档迁移（Task 1） |
| 53ba5e3 | NormalizeQuest 接入迁移、CurrentQuest 读槽（Task 2）、接取写槽（Task 3） |
| a86e1d4 | 交付写槽 + QuestLog 完成时刻 + 重复交付幂等（Task 4） |
| d7c56d0 | 事件钩子遍历所有槽（Task 5） |
| daa6779 | 移除假任务兜底（Task 6） |
| ad83394 | 471 按 client_known 白名单（Task 7） |
| 575d988 | 奖励发金钱 + 对齐客户端表（Task 8） |
| f876532 | 483 放弃 / 487 寻路 / 477 奖励面板 / 475 歌词（Task 9–11） |
| 713b1fc | 主线 51 环串跑回归（Task 12） |

整包回归：新增用例全绿；仅剩两条**改动前既有**失败（`TestBuildShowQuestPanelWireFormat`、
`TestShajieTempExitNPC_NoTeamReloginExit`，已在基线 worktree 复现，与本轮无关）。

执行期偏差（已裁定）：
- `executing-plans` 的 bash 辅助脚本在本机不可用（只有 PowerShell），改用手工 ledger + 逐任务提交。
- 槽访问器采取「双写」策略：`AddQuestCount` / `MarkQuestStepDone` 同时写槽与旧字段，
  保证旧读方（面板/旧逻辑）不回归；`Quests` 是枚举权威，旧字段是兼容镜像。
- 命中「主线还停在旧字段」的兼容路径：`questSlotsMatching` 会把 `ActiveQuestID` 也纳入候选，
  `EnsureQuestSlot` 首次建槽时继承 `QuestStepIndex`。
