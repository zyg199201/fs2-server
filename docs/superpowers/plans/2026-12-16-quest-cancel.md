# 放弃任务补全（非任务槽任务）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让任务面板的 483「放弃任务」覆盖斩妖、护送/星灵、万兽鼎、杀劫四类非任务槽任务，并拒绝序章任务且把它的放弃按钮置灰。

**Architecture:** 服务端 `HandleCancelMission` 按任务家族分派：日常支线直接清状态 + 469 下架；杀劫 `sj_*` 走新钩子 `Server.ShajieAbandon`，由 `main.go` 接到 `handlers.ShajieAbandonLeave`，复用现有「真退出副本 + 退队」链路；序章 `newbie_jq*` 只回提示。客户端只改 `panel2/task/task_panel.lua` 的一处放弃按钮判定。

**Tech Stack:** Go（`fs2server` 根包 + `handlers` 子包，白盒 `_internal_test.go`）、LuaJIT 2.0 字节码补丁（`game.db` / `game.fsidx`）。

**Spec:** `E:\封神2\fs2_server\docs\superpowers\specs\2026-12-16-放弃任务补全-design.md`

## Global Constraints

- 提示文案逐字：`序章任务不能放弃。`、`当前无法退出副本，请稍后再试。`、`你没有这个任务。`、`主线任务不能放弃。`（现有）。
- 放弃成功不发奖励、不加活动进度、不改 `EscortDone`/`EscortIndex`、不扣每日次数，只写日志 `quest: uid=%d 放弃任务 %q`。
- 杀劫放弃的 470/469 由退本链路 `ClearActive → QuestFinish` 负责，483 分支不重复发 469。
- 落盘沿用现有 helper（`SaveQuestProgress` / `escortSave` / `saveWanshouState`），`s.Cfg == nil` 时自然跳过。
- 所有命令在 `E:\封神2\fs2_server` 下执行，先设 `$env:GOCACHE="E:\封神2\fs2_server\.gocache"`；Windows PowerShell 不支持 `&&`。
- Python 工具一律用 `py`（3.14 带 lupa；`python` 是沙箱 3.13 没装 lupa）。
- 改客户端 `game.db` 前先备份 `game.db` 与 `game.fsidx`；补丁需重启客户端生效。

## Review Focus

1. 连点/两次 483（尤其 `sj_*`）：第二次必须只回「你没有这个任务。」，不二次退本、不二次退队 —— Task 2 的 `TestCancelShajieQuestTwiceIsIdempotent`。
2. 队长在副本内放弃杀劫：`HandleLeave` 自动移交队长，剩余队员收到新 648/339 —— Task 3 的 `TestShajieAbandonLeave_LeaderTransfers`。
3. 已暂离（成员状态 -1）时放弃杀劫：直接真退本 + 离队，不留 -1 成员残留 —— Task 3 的 `TestShajieAbandonLeave_TempLeaveMemberLeavesCleanly`。
4. 退本被拒（无权威 ExitPos / 已有退本在途 / 钩子为 nil）：只提示，任务状态与队伍都不变 —— Task 2 的 `TestCancelShajieQuestHookFailsKeepsState`、Task 3 的 `TestShajieAbandonLeave_ExitFailKeepsTeam`。
5. 客户端只追加 `newbie_jq` 判定，原有「主线」判定保留，`sj_*` 按钮仍可点 —— Task 5 的回读 diff 校验。

---

### Task 1: 483 分支——斩妖 / 护送 / 万兽鼎 真放弃

**Files:**
- Modify: `quest_cancel.go`（`HandleCancelMission`）
- Test: `quest_cancel_internal_test.go`

**Interfaces:**
- Consumes: `zhanmoTask`、`zhanmoNeed`、`zhanmoFighterID`（均在 `quest.go` / `fightflow.go` 同包常量）；`s.removeEscortFollower(sess, st)`、`escortSave(s, st)`、`s.saveWanshouState(st)`、`s.SaveQuestProgress(st)`、`buildSceneDelCharPacket(uint32)`、`ActivityDailyUsed(st, ActivityZhanYaoFinish)`。
- Produces: `HandleCancelMission` 在 `st.QuestSlot(taskID) == nil` 之后新增三个分支（`zhanmoTask` / `st.EscortTaskID` / `st.WanshouQuestID`）；后续 Task 2 在同一位置继续追加。

- [ ] **Step 1: 写失败测试（追加到 `quest_cancel_internal_test.go` 末尾，并补一个 `hasTip` 小助手）**

```go
// hasTip 判断帧流里是否有一条 327 对白包含指定文案。
func hasTip(frames [][]byte, text string) bool {
	for _, f := range frames {
		if payloadPID(f) == 327 && strings.Contains(string(f), text) {
			return true
		}
	}
	return false
}

// 斩妖：放弃清 QuestID/ZhanmoKills/ZhanmoNeed + 469 + 41 移除斩妖怪，不动每日次数。
func TestCancelZhanmoQuestClearsState(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 11, Level: 20, QuestID: zhanmoTask, ZhanmoKills: 2, ZhanmoNeed: zhanmoNeed}
	sess.actor = &PlayerActor{UID: 11, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload(zhanmoTask))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestID != "" || st.ZhanmoKills != 0 || st.ZhanmoNeed != 0 {
		t.Fatalf("放弃斩妖后状态未清: QuestID=%q kills=%d need=%d", st.QuestID, st.ZhanmoKills, st.ZhanmoNeed)
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
	if !hasPID(frames, 41) {
		t.Fatal("应下发 41 移除斩妖怪实体")
	}
	if used := ActivityDailyUsed(st, ActivityZhanYaoFinish); used != 0 {
		t.Fatalf("放弃不应计次: used=%d", used)
	}
}

// 护送（每日/星灵同一套）：清字段 + 469 + 41 移除跟随实体，不动 EscortDone。
func TestCancelEscortQuestClearsStateKeepsDone(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 12, Level: 20, SceneID: 1001, EscortTaskID: "cg_hsziM001", EscortKind: 1,
		EscortEndScene: 1002, EscortInDest: true, EscortArrived: true, EscortDone: 1}
	sess.actor = &PlayerActor{UID: 12, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("cg_hsziM001"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.EscortTaskID != "" || st.EscortKind != 0 || st.EscortEndScene != 0 || st.EscortInDest || st.EscortArrived {
		t.Fatalf("放弃护送后状态未清: task=%q kind=%d end=%d inDest=%v arrived=%v",
			st.EscortTaskID, st.EscortKind, st.EscortEndScene, st.EscortInDest, st.EscortArrived)
	}
	if st.EscortDone != 1 {
		t.Fatalf("放弃不应改每日次数: done=%d want 1", st.EscortDone)
	}
	if !hasPID(frames, 469) || !hasPID(frames, 41) {
		t.Fatal("护送放弃应下发 469 + 41")
	}
}

// 万兽鼎：清 WanshouQuestID/WanshouKills + 469。
func TestCancelWanshouQuestClearsState(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 13, Level: 50, WanshouQuestID: "cg_wszdM002", WanshouKills: 3}
	sess.actor = &PlayerActor{UID: 13, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("cg_wszdM002"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.WanshouQuestID != "" || st.WanshouKills != 0 {
		t.Fatalf("放弃万兽鼎后状态未清: id=%q kills=%d", st.WanshouQuestID, st.WanshouKills)
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
}

// 未知任务 id 仍走原兜底提示。
func TestCancelUnknownQuestTip(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 14}
	sess.actor = &PlayerActor{UID: 14, State: st}
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("cg_nopeM001"))
	frames := drainFrames(ch, 50*time.Millisecond)
	if !hasTip(frames, "你没有这个任务。") {
		t.Fatal("未知任务应提示「你没有这个任务。」")
	}
}
```

（`strings` 补充进测试文件 import。）

- [ ] **Step 2: 跑测试确认失败**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestCancelZhanmoQuestClearsState|TestCancelEscortQuestClearsStateKeepsDone|TestCancelWanshouQuestClearsState|TestCancelUnknownQuestTip" -count=1 .
```
Expected: 三个新用例 FAIL（状态未清 / 无 469），`TestCancelUnknownQuestTip` PASS。

- [ ] **Step 3: 在 `HandleCancelMission` 里实现三个分支**

`st.QuestSlot(taskID) == nil` 之后依次判断（`if` 链，命中后 `return`）：

```go
// 斩妖：清任务与击杀进度，移除斩妖怪实体 299999（id 见 fightflow.go zhanmoFighterID）。
if taskID == zhanmoTask {
	if st.QuestID != taskID {
		s.tipQuest(sess, "你没有这个任务。")
		return
	}
	st.QuestID = ""
	st.ZhanmoKills = 0
	st.ZhanmoNeed = 0
	s.sendPacket(sess, buildSceneDelCharPacket(uint32(zhanmoFighterID)))
	s.sendPacket(sess, BuildDelMission(taskID, 0))
	s.SaveQuestProgress(st)
	log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
	return
}

// 护送（每日护送与星灵护送共用 EscortTaskID）：清字段、移除跟随实体、469。
if st.EscortTaskID != "" && taskID == st.EscortTaskID {
	s.removeEscortFollower(sess, st)
	st.EscortTaskID = ""
	st.EscortKind = 0
	st.EscortEndScene = 0
	st.EscortInDest = false
	st.EscortArrived = false
	s.sendPacket(sess, BuildDelMission(taskID, 0))
	escortSave(s, st)
	log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
	return
}

// 万兽鼎常规任务：清阶段与击杀数、469。
if st.WanshouQuestID != "" && taskID == st.WanshouQuestID {
	st.WanshouQuestID = ""
	st.WanshouKills = 0
	s.sendPacket(sess, BuildDelMission(taskID, 0))
	s.saveWanshouState(st)
	log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
	return
}
```

- [ ] **Step 4: 跑测试确认全绿（含既有取消/寻路用例）**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestCancel|TestTransToMission" -count=1 .
```
Expected: `ok fs2server`。

- [ ] **Step 5: 提交**

```powershell
git add -- quest_cancel.go quest_cancel_internal_test.go; git commit -q -m "feat(quest): 483 放弃斩妖/护送/万兽鼎任务" -- quest_cancel.go quest_cancel_internal_test.go
```

---

### Task 2: 483 分支——序章拒绝 + 杀劫 `sj_*` 调 `ShajieAbandon` 钩子

**Files:**
- Modify: `server.go`（`Server` 加钩子字段，紧跟现有 `ShajieLeave` 字段之后）
- Modify: `quest_cancel.go`（`HandleCancelMission` 追加 `sj_` 与 `newbie_jq` 分支）
- Test: `quest_cancel_internal_test.go`

**Interfaces:**
- Produces: `Server.ShajieAbandon func(uid uint32) bool`（nil 视为拒绝）；`HandleCancelMission` 对 `sj_*` 的行为：命中当前 `st.QuestID` 且 `st.ShajieCopyName != ""` 时调 `s.ShajieAbandon(st.UID)`，返回 false 回 `当前无法退出副本，请稍后再试。`。

- [ ] **Step 1: 写失败测试（追加到 `quest_cancel_internal_test.go`）**

```go
// 序章任务拒绝放弃并给出准确提示，状态不变。
func TestCancelNewbieQuestRejected(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 15, NewbieStage: 9, NewbieStep: 1}
	sess.actor = &PlayerActor{UID: 15, State: st}
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("newbie_jqM009"))
	frames := drainFrames(ch, 50*time.Millisecond)
	if st.NewbieStage != 9 || st.NewbieStep != 1 {
		t.Fatalf("序章状态不应变: stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if !hasTip(frames, "序章任务不能放弃。") {
		t.Fatal("应提示「序章任务不能放弃。」")
	}
}

// 杀劫：在副本里放弃 → 调 ShajieAbandon 钩子；483 自己不重复清状态/发 469。
func TestCancelShajieQuestCallsAbandonHook(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 16, QuestID: "sj_bdqsM001", ShajieCopyName: "冰冻岐山"}
	sess.actor = &PlayerActor{UID: 16, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 1 {
		t.Fatalf("ShajieAbandon 调用次数=%d want 1", called)
	}
	if st.QuestID != "sj_bdqsM001" {
		t.Fatal("483 分支不应自行清 QuestID（由退本链路 ClearActive/QuestFinish 负责）")
	}
	if frames := drainFrames(ch, 50*time.Millisecond); hasPID(frames, 469) {
		t.Fatal("483 分支不应重复下发 469")
	}
}

// 杀劫：钩子拒绝（无权威 ExitPos / 已在退本中）→ 提示，状态不变。
func TestCancelShajieQuestHookFailsKeepsState(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 17, QuestID: "sj_bdqsM001", ShajieCopyName: "冰冻岐山"}
	sess.actor = &PlayerActor{UID: 17, State: st}
	srv.ShajieAbandon = func(uid uint32) bool { return false }
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if st.QuestID != "sj_bdqsM001" || st.ShajieCopyName != "冰冻岐山" {
		t.Fatalf("钩子拒绝后状态不应变: %+v", st)
	}
	if frames := drainFrames(ch, 50*time.Millisecond); !hasTip(frames, "当前无法退出副本，请稍后再试。") {
		t.Fatal("应提示「当前无法退出副本，请稍后再试。」")
	}
}

// 杀劫脏档：任务在但人已不在副本（ShajieCopyName 空）→ 直接清 QuestID + 469，不调钩子。
func TestCancelShajieQuestStaleClearsWithoutHook(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 18, QuestID: "sj_bdqsM001"}
	sess.actor = &PlayerActor{UID: 18, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 0 || st.QuestID != "" {
		t.Fatalf("脏档不应调钩子且应清 QuestID: called=%d QuestID=%q", called, st.QuestID)
	}
	if frames := drainFrames(ch, 50*time.Millisecond); !hasPID(frames, 469) {
		t.Fatal("脏档应下发 469")
	}
}

// 连点两次：第一次钩子清掉 QuestID，第二次只提示「你没有这个任务。」且不再调钩子。
func TestCancelShajieQuestTwiceIsIdempotent(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 19, QuestID: "sj_bdqsM001", ShajieCopyName: "冰冻岐山"}
	sess.actor = &PlayerActor{UID: 19, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; st.QuestID = ""; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	srv.HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 1 {
		t.Fatalf("连点两次只应调用一次钩子, got %d", called)
	}
	frames := drainFrames(ch, 50*time.Millisecond)
	if !hasTip(frames, "你没有这个任务。") {
		t.Fatal("第二次应提示「你没有这个任务。」")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestCancelNewbieQuestRejected|TestCancelShajieQuest" -count=1 .
```
Expected: 编译失败（`srv.ShajieAbandon` 未定义），随后 FAIL（提示/分支未实现）。

- [ ] **Step 3: 加钩子字段并实现两个分支**

`server.go` 在 `ShajieLeave func(uid uint32)` 之后加：

```go
// ShajieAbandon 是 483 放弃杀劫任务（sj_*）时的钩子：真退出副本并同时离队。
// 由 main 注入为 handlers.ShajieAbandonLeave + exitShajieCopy(a,false)；
// 返回 false 表示退本未受理（无权威 ExitPos / 已有退本在途 / 会话异常），483 只提示不改状态。
// nil = 视为拒绝（测试环境安全）。
ShajieAbandon func(uid uint32) bool
```

`quest_cancel.go` 在万兽鼎分支之后、末尾兜底提示之前追加：

```go
// 杀劫副本节点（sj_*）：放弃 = 真退出副本 + 同时离队，清理交给退本链路。
if strings.HasPrefix(taskID, "sj_") {
	if st.QuestID != taskID {
		s.tipQuest(sess, "你没有这个任务。")
		return
	}
	if st.ShajieCopyName == "" {
		// 脏档：任务在但人已不在副本，直接清任务下架。
		st.QuestID = ""
		s.sendPacket(sess, BuildDelMission(taskID, 0))
		s.SaveQuestProgress(st)
		log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
		return
	}
	if s.ShajieAbandon == nil || !s.ShajieAbandon(st.UID) {
		s.tipQuest(sess, "当前无法退出副本，请稍后再试。")
		return
	}
	log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
	return
}

// 序章任务链：线性强制任务，没有重接入口，拒绝并让客户端按钮保持置灰。
if strings.HasPrefix(taskID, "newbie_jq") {
	s.tipQuest(sess, "序章任务不能放弃。")
	return
}
```

- [ ] **Step 4: 跑测试确认全绿**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestCancel|TestTransToMission" -count=1 .
```
Expected: `ok fs2server`。

- [ ] **Step 5: 提交**

```powershell
git add -- server.go quest_cancel.go quest_cancel_internal_test.go; git commit -q -m "feat(quest): 483 杀劫任务放弃=退本+离队钩子；序章拒绝放弃" -- server.go quest_cancel.go quest_cancel_internal_test.go
```

---

### Task 3: `handlers.ShajieAbandonLeave`——真退出副本 + 离队

**Files:**
- Modify: `handlers/shajie_group.go`
- Test: `handlers/shajie_group_internal_test.go`

**Interfaces:**
- Consumes: `GroupLeave`、`SendGroupInfoEmpty(a, cfg)`、`broadcastGroupInfo(cfg, tm, teamID, uids)`、`broadcastTeamInfo(cfg, tm, teamID, uids)`、`sendPlayerLockTo(a, cfg, 0)`、`tm.ByUID / HandleLeave / LeaderOf / TeamByID / MemberUIDs / SetTempLeave`。
- Produces: `func ShajieAbandonLeave(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, exitCopy func(a *fs2server.PlayerActor, team *fs2server.Team) bool) bool`（Task 4 的 `main.go` 调用它）。

- [ ] **Step 1: 写失败测试（追加到 `handlers/shajie_group_internal_test.go`）**

```go
// 非队长在副本内放弃杀劫：先退本 hook，再离队；离队者收到空 648，剩余成员收到刷新。
func TestShajieAbandonLeave_LeavesTeamAndRefreshesRest(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w) // uid 2（非队长）
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	called := 0
	ok := ShajieAbandonLeave(cfg, tm, a, func(x *fs2server.PlayerActor, team *fs2server.Team) bool {
		called++
		if x != a || team == nil || team.ID == 0 {
			t.Fatalf("exitCopy 入参不对: actor=%v team=%v", x, team)
		}
		return true
	})
	if !ok || called != 1 {
		t.Fatalf("ShajieAbandonLeave=%v called=%d want true/1", ok, called)
	}
	if tm.ByUID(2) != nil {
		t.Fatal("放弃杀劫后应已离队")
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if members, ok := got[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 0 {
		t.Fatalf("离队者应收到空 648: %v", got[0])
	}
	// 剩余队员（uid1 队长）收到刷新后的 648，成员只剩 2 人。
	rest := readShajieReply(t, cfg, w.ByUID(1), cfg.ByName(fnClientGroupUpdateInfo).ID)
	if members, ok := rest[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 2 {
		t.Fatalf("剩余队员 648 应为 2 人: %v", rest[0])
	}
}

// 队长在副本内放弃杀劫：队长自动移交且自己也离队。
func TestShajieAbandonLeave_LeaderTransfers(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := w.ByUID(1)
	a.State.ShajieCopyName = "冰冻岐山"
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return true })
	if !ok || tm.ByUID(1) != nil {
		t.Fatalf("队长放弃应成功且离队: ok=%v inTeam=%v", ok, tm.ByUID(1))
	}
	if nl := tm.LeaderOf(1); nl == 0 {
		t.Fatal("队长离队后应有新队长")
	}
}

// 无队伍：只走 exitCopy + 空 648，不 panic。
func TestShajieAbandonLeave_NoTeamOnlyEmpty648(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a9 := &fs2server.PlayerActor{
		UID: 9, State: &fs2server.PlayerState{UID: 9, Name: "p9", ShajieCopyName: "冰冻岐山"},
		In: make(chan fs2server.Msg, 4), Out: make(chan []byte, 16),
	}
	w.Register(a9)
	called := 0
	ok := ShajieAbandonLeave(cfg, tm, a9, func(*fs2server.PlayerActor, *fs2server.Team) bool { called++; return true })
	if !ok || called != 1 {
		t.Fatalf("无队伍也应走 exitCopy: ok=%v called=%d", ok, called)
	}
	got := readShajieReply(t, cfg, a9, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if members, ok := got[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 0 {
		t.Fatalf("无队伍放弃应收到空 648: %v", got[0])
	}
}

// exitCopy 拒绝（无权威 ExitPos / 已在退本中）：不离队、不发帧。
func TestShajieAbandonLeave_ExitFailKeepsTeam(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return false })
	if ok {
		t.Fatal("exitCopy 失败应返回 false")
	}
	if tm.ByUID(2) == nil {
		t.Fatal("退本失败不应离队")
	}
	if frames := drainFrames(a, 30*time.Millisecond); len(frames) != 0 {
		t.Fatalf("退本失败不应下发任何帧, got %d", len(frames))
	}
}

// 已暂离（-1）成员放弃杀劫：同样直接真退 + 离队，不留 -1 残留。
func TestShajieAbandonLeave_TempLeaveMemberLeavesCleanly(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	if !tm.SetTempLeave(2, true) {
		t.Fatal("设置暂离失败")
	}
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return true })
	if !ok || tm.ByUID(2) != nil {
		t.Fatalf("暂离成员放弃应直接离队: ok=%v inTeam=%v", ok, tm.ByUID(2))
	}
}
```

（测试文件若缺 `time` import 需补上。）

- [ ] **Step 2: 跑测试确认失败**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestShajieAbandonLeave" -count=1 ./handlers
```
Expected: 编译失败 `undefined: ShajieAbandonLeave`。

- [ ] **Step 3: 实现 `ShajieAbandonLeave`（把 `GroupLeave.realLeave` 的退队后半段抽成包内 helper 复用）**

在 `handlers/shajie_group.go` 中把 `realLeave` 改成「hook + 后半段 helper」两段（行为不变），新增导出入口：

```go
// leaveTeamAfterRealExit 是真退本后的退队广播（原 GroupLeave.realLeave 后半段，逐帧口径不变）。
func leaveTeamAfterRealExit(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, team *fs2server.Team) {
	teamID := team.ID
	tm.HandleLeave(a.UID)
	if err := SendGroupInfoEmpty(a, cfg); err != nil {
		log.Printf("shajie_group: 658 离队者空 648 发送失败 uid=%d: %v", a.UID, err)
	}
	newLeader := tm.LeaderOf(a.UID)
	if newLeader == 0 {
		newLeader = team.LeaderUID
	}
	if tm.TeamByID(teamID) == nil {
		return
	}
	rest := tm.MemberUIDs(newLeader)
	if len(rest) == 0 {
		return
	}
	broadcastGroupInfo(cfg, tm, teamID, rest)
	broadcastTeamInfo(cfg, tm, teamID, rest)
}

// ShajieAbandonLeave 是 483 放弃杀劫任务时的「真退出副本 + 同时离队」入口。
// 与 658/331 的两段式（先暂离再离开）不同：跳过暂离，直接真退本 + 退队。
// exitCopy 先执行（清副本进度 + 异步切图）；返回 false 时不动队伍、不发帧并返回 false。
// 无队伍时只发空 648（与 ShajieLeaveFromMenu 无队伍兜底同口径）。
func ShajieAbandonLeave(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, exitCopy func(a *fs2server.PlayerActor, team *fs2server.Team) bool) bool {
	if cfg == nil || tm == nil || a == nil || exitCopy == nil {
		return false
	}
	team := tm.ByUID(a.UID)
	if !exitCopy(a, team) {
		return false
	}
	if team == nil {
		if err := SendGroupInfoEmpty(a, cfg); err != nil {
			log.Printf("shajie_group: 放弃杀劫离队者空 648 发送失败 uid=%d: %v", a.UID, err)
		}
		return true
	}
	sendPlayerLockTo(a, cfg, 0)
	leaveTeamAfterRealExit(cfg, tm, a, team)
	return true
}
```

`realLeave` 改为：

```go
func (h GroupLeave) realLeave(a *fs2server.PlayerActor, team *fs2server.Team) {
	if h.OnLeave != nil {
		h.OnLeave(a, team)
	}
	leaveTeamAfterRealExit(h.Cfg, h.TM, a, team)
}
```

- [ ] **Step 4: 跑测试确认全绿（含既有杀劫组队/离开用例）**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go test -run "TestShajieAbandonLeave|TestShajieLeaveFromMenu|TestGroupLeave|TestTeamLeaveUnchangedInCopy" -count=1 ./handlers
```
Expected: `ok fs2server/handlers`。

- [ ] **Step 5: 提交**

```powershell
git add -- handlers/shajie_group.go handlers/shajie_group_internal_test.go; git commit -q -m "feat(shajie): 放弃杀劫任务=真退出副本并离队（ShajieAbandonLeave）" -- handlers/shajie_group.go handlers/shajie_group_internal_test.go
```

---

### Task 4: `main.go` 接线 `srv.ShajieAbandon` + 全量校验

**Files:**
- Modify: `cmd/fs2server/main.go`（紧跟 `srv.ShajieLeave` 赋值之后）

**Interfaces:**
- Consumes: Task 3 的 `handlers.ShajieAbandonLeave(cfg, tm, a, exitCopy)`、同作用域的 `world`、`teams`、`rpcCfg`、`exitShajieCopy(a, keepProgress) bool`（已在本文件定义）、Task 2 的 `Server.ShajieAbandon`。
- Produces: 线上 483 → `ShajieAbandon` → `exitShajieCopy(a,false)` → `ClearActive`（470/469 + 清副本字段 + 落盘）→ `ReenterSceneForAsync` 回 ExitPos；随后 `HandleLeave` + 空 648 + 剩余成员刷新。

- [ ] **Step 1: 接线**

在 `srv.ShajieLeave = func(uid uint32) { ... }` 代码块之后加：

```go
// 483 放弃杀劫任务：跳过暂离，直接真退出副本 + 离队。
// exitShajieCopy(a,false) 负责 ClearActive（含 470/469）与异步回 ExitPos，
// 投递失败（无权威 ExitPos / 已有退本在途）返回 false，此时不动队伍。
srv.ShajieAbandon = func(uid uint32) bool {
	a := world.ByUID(uid)
	if a == nil {
		return false
	}
	return handlers.ShajieAbandonLeave(rpcCfg, teams, a, func(a *fs2server.PlayerActor, _ *fs2server.Team) bool {
		return exitShajieCopy(a, false)
	})
}
```

- [ ] **Step 2: 编译 + 全量测试**

Run:
```powershell
$env:GOCACHE="E:\封神2\fs2_server\.gocache"; go build ./...; go test -count=1 . ./handlers
```
Expected: 编译通过，两个包 `ok`。

- [ ] **Step 3: 提交**

```powershell
git add -- cmd/fs2server/main.go; git commit -q -m "feat(shajie): 483 放弃杀劫任务接线真退本+离队" -- cmd/fs2server/main.go
```

---

### Task 5: 客户端 `panel2/task/task_panel.lua` 放弃按钮判定（序章置灰）

**Files:**
- Create: `E:\封神2\客户端补丁\task_panel.lua`（从 `game.db` 真实字节码反编译出的基线 + 1 处改动）
- Modify: `E:\封神2\script\game.db`、`E:\封神2\script\game.fsidx`、`E:\封神2\客户端补丁\README.md`（追加一节改动记录）

**Interfaces:**
- Consumes: `py E:\封神2\tmp\dump_lua_res.py <资源名> <输出路径>`（从 game.db 导出并反编译）、`py E:\封神2\fs2_emu_dev\tools\db_lua_patch.py <资源名> <源文件> --db E:\封神2\script\game.db`、`py E:\封神2\tmp\fsidx_patch.py <fsidx路径> <资源名> <新字节数>`。

- [ ] **Step 1: 备份并导出基线**

```powershell
Copy-Item E:\封神2\script\game.db E:\封神2\script\game.db.bak_taskgiveup_20261216
Copy-Item E:\封神2\script\game.fsidx E:\封神2\script\game.fsidx.bak_taskgiveup_20261216
py E:\封神2\tmp\dump_lua_res.py panel2/task/task_panel.lua E:\封神2\客户端补丁\task_panel.lua
```
Expected: 输出 `bytes=... outlen=...`，源码里能找到 `string.find(task.任务名, TEXT("主线"))` 与 `self.btn_giveup:enable(false)`（`_offline` 的 `.dec` 是旧快照，必须以本次导出文本为准）。

- [ ] **Step 2: 改 `update_selected_task` 一处判定**

把：

```lua
	if string.find(task.任务名, TEXT("主线")) then
		self.btn_giveup:enable(false)
	else
		self.btn_giveup:enable(true)
	end
```

改成：

```lua
	if string.find(task.任务名 or "", TEXT("主线")) or string.find(tostring(id), "^newbie_jq") then
		self.btn_giveup:enable(false)
	else
		self.btn_giveup:enable(true)
	end
```

（`sj_*` 不置灰，点击后由服务端执行退本 + 离队。）

- [ ] **Step 3: 编译写库 + 同步 fsidx**

```powershell
py E:\封神2\fs2_emu_dev\tools\db_lua_patch.py panel2/task/task_panel.lua E:\封神2\客户端补丁\task_panel.lua --db E:\封神2\script\game.db
```
记下输出的「新大小 N」，然后：
```powershell
py E:\封神2\tmp\fsidx_patch.py E:\封神2\script\game.fsidx panel2/task/task_panel.lua N
```
Expected: db 脚本输出 `更新行数: 1 md5: ...`；fsidx 脚本输出 `已写回 ...` 或 `已是目标大小，无需改动`。

- [ ] **Step 4: 回读校验**

```powershell
py E:\封神2\tmp\dump_lua_res.py panel2/task/task_panel.lua E:\封神2\tmp\task_panel_verify.lua
```
Expected: 反编译文本能搜到 `^newbie_jq` 这一次改动，其余行与 Step 1 导出的基线逐行一致（仅这 1 个 hunk）。

- [ ] **Step 5: 记录到 `客户端补丁/README.md` 并提交**

在 README 末尾追加「第六次改动（2026-12-16）：任务面板序章任务放弃按钮置灰」，写明资源名、字节数、md5、备份文件名、回滚步骤（覆盖备份 + 重开客户端）、生效条件（重开客户端；退出时若重写 fsidx 需再跑一次 `fsidx_patch.py`）。

```powershell
git add -- 客户端补丁/task_panel.lua 客户端补丁/README.md; git commit -q -m "feat(ui): 任务面板序章任务放弃按钮置灰" -- 客户端补丁/task_panel.lua 客户端补丁/README.md
```
（`script/game.db` 与 `script/game.fsidx` 是否纳入 git 以仓库现状为准，不入库也不强加。）

---

## 收尾验证（手动真机）

- 重编 Go 服务端并重启（`go build -o fs2server.exe ./cmd/fs2server`），重开客户端。
- 序章任务：面板「放弃任务」按钮置灰。
- 接斩妖/护送/万兽鼎 → 点「放弃任务」→ 任务从面板消失，可回原 NPC 菜单重新接取，每日次数不变。
- 组队进杀劫副本 → 点任务面板「放弃任务」→ 角色直接回城、任务栏清空、自己已离队，剩余队员面板刷新；队长放弃时队长自动移交。