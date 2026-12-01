# Go 后端内容链补齐（最小闭环）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让 Go 服务端在真机客户端上走通 注册 → 建号 → 进图见 NPC → 接/交斩妖任务 → 打一场战斗 → 升级，替代 Python stub 的最小闭环。

**Architecture:** 以 Python `stub_login.py` 为行为规范逐段移植，协议层 `proto/` 冻结；新建 `school.go`/`npcs.go`/`fightbuilder/`/`fightflow.go`/`skills_data.json`，扩展 `login.go`/`state.go`/`handlers/fight.go`；沿用 msgpack 存档与零锁 actor 纪律。

**Tech Stack:** Go 1.26+（modernc.org/sqlite 已传入），msgpack v5，embed，Python 3.14（仅用于一次性数据导出与 golden 参照，非运行时依赖）。

**Spec:** `docs/superpowers/specs/2026-12-01-go-content-chain-design.md`（含 §7 Builder check 决议，本计划逐条落实）

## Global Constraints

- 协议层冻结：`proto/*.go` 不改（golden 测试锁定）；只保留已提交的 M1.1/M1.2 修复。
- 战斗规则：`19`/`20` 每回合各一次；`15` 必须在动作列表 `1..2` 内；负数=伤害；中文命令 UTF-8；`61` 与"战斗立即结束"互斥；`#k(iGrade)` 注入。
- 数据源：`skills.json` + `skill_overrides.json` 111 条；`skills_data.json` 由 D1-lite 导出；`npcs.json` 276 NPC/40 场景；任务 `zhixian_zyM001` 经验从 `tasks.json` 索引。
- 存档：msgpack 每玩家文件；`PlayerState` 增 scene_id/pos_x/pos_y，旧档零值兜底 scene=1001/pos=(100,100)；新号 scene=1002/pos=(483,330)。
- 测试端口：`127.0.0.1:0` 随机端口；真机验收才切 19800（用户已确认可协调）。
- 门禁：每任务 `go build ./... && go vet ./...`；里程碑 `go test -count=1 ./...`；`-race` 本机无 cgo 以 `-count=10` 替代。

## Review Focus

- 战斗回合重复发 `19`/`20` → 客户端 CD/状态减倍、回合跳号 → M4 WireBuilder 单测断言次数。
- 建号只回空包不落盘 → 新玩家进不来 → M2 测试断言新 UID 文件存在且 271/273 回包正确。
- 进图顺序错（284 在 290 后 / 推 29）→ 客户端卡加载/角色漂移 → M2 回环测试锁帧序。
- 真机中文命令乱码 → GBK/UTF-8 用错 → M4 测试断言"战斗立即结束"UTF-8、`65` UTF-8。
- 存档竞态/UID 冲突 → 测试 TempDir 清理失败或覆盖角色 → M1 任务把存档走 actor，M2 UID 分配加锁。

---

### Task 1: 心跳 1040→1039 与账号落盘（M1 剩余）

**Files:**
- Modify: `login.go`（pid 1040 分支、fast_register 落盘）
- Test: `test/server_test.go`

**Interfaces:**
- Consumes: `Server.sendPacket(sess, []byte)`, `proto` 帧构造。
- Produces: `HandlePing` 行为（1040→1039，316 不回）；`ensureAccount` 持久化（重启后 verify 直接过）。

- [ ] **Step 1: 写失败测试** — `TestPingReturn`: 构造 session，发 1040 帧，断言回包 pid=1039；发 316 断言无 297。`TestRegisterPersists`: 用 pid=71 注册账号，重建 Server/Store，断言账号仍在。
- [ ] **Step 2: 跑测试确认失败** — `go test ./test -run 'TestPingReturn|TestRegisterPersists' -count=1`，预期 FAIL（未实现）。
- [ ] **Step 3: 实现心跳与落盘** — login.go 的 dispatch 加 1040→1039；fast_register/ensureAccount 写入账号文件（与 players 同目录的 accounts.msgpack 或等价），启动时加载。
- [ ] **Step 4: 跑测试通过** — 同上命令，预期 PASS。
- [ ] **Step 5: 提交** — `git add login.go test/server_test.go && git commit -m "M1: 心跳 1040->1039 + 账号注册落盘"`

### Task 2: SaveMsg actor 实装与 logout 竞态（M1.5）

**Files:**
- Modify: `actor.go`（SaveMsg.Apply）、`login.go`（logout 路径）
- Test: `test/server_test.go`

**Interfaces:**
- Consumes: `SavePlayer(dir, uid, st)`。
- Produces: `SaveMsg` 在 actor goroutine 内落盘；战斗/任务改状态后投递 SaveMsg；logout 等待落盘完成再关连接。

- [ ] **Step 1: 写失败测试** — `TestSaveMsgNoTempDirRace`: 并发 SaveMsg + logout + t.TempDir 清理，重复 20 次，无 unlinkat 失败。
- [ ] **Step 2: 跑测试确认失败** — `go test ./test -run TestSaveMsgNoTempDirRace -count=10`，预期偶发 FAIL。
- [ ] **Step 3: 实现 SaveMsg** — `SaveMsg.Apply` 调 `SavePlayer`；新增 ack channel；logout 在 actor goroutine 内完成存档后返回。
- [ ] **Step 4: 跑测试通过** — 同上命令 20 轮全绿。
- [ ] **Step 5: 提交** — `git add actor.go login.go test/server_test.go && git commit -m "M1: SaveMsg actor 内落盘消除 logout 竞态"`

### Task 3: D1-lite 技能公式导出（M4 前置数据）

**Files:**
- Create: `fs2_emu_dev/tools/export_skills_go.py`（一次性 Python 脚本）
- Create: `fs2_server/embed/data/skills_data.json`（111 条导出产物）
- Test: `test/skills_data_test.go`

**Interfaces:**
- Consumes: `fs2_emu_dev/data/skills.json`, `skill_overrides.json`, `_offline/exported/data/info/info_skill_config.lua.dec`。
- Produces: 每条 `{id, name, desc, formula, need, cd, grade, school, scope, passive}` 的 JSON，111 条，可被 `encoding/json` 解析。

- [ ] **Step 1: 写脚本** — 用 `skill_formula.load_config()` 解析 .dec，对 skills.json 每个 key（111 个）取 desc/need/cd/grade 写入 JSON；skill_overrides.json 覆盖同名字段。
- [ ] **Step 2: 跑脚本生成产物** — `python fs2_emu_dev/tools/export_skills_go.py`，断言输出 JSON 数组长度 111。
- [ ] **Step 3: 写 Go 单测** — `TestSkillsDataLoad`: 加载 embed JSON，断言 len=111，抽查 1110103 有 formula 与 need 非空。
- [ ] **Step 4: 跑测试通过** — `go test ./test -run TestSkillsDataLoad -count=1`。
- [ ] **Step 5: 提交** — `git add fs2_emu_dev/tools/export_skills_go.py fs2_server/embed/data/skills_data.json test/skills_data_test.go`（脚本在父仓 fs2_emu_dev，不归 fs2_server git；只提交 Go 侧产物与测试）.

### Task 4: PlayerState 扩展 + school.go 建号（M2）

**Files:**
- Modify: `state.go`（加 SceneID/PosX/PosY/Quest/Zhanmo）
- Create: `school.go`
- Test: `test/school_test.go`

**Interfaces:**
- Consumes: `embed/info/info_leading_role.lua.dec`（ICON_TO_SCHOOL 六门派表硬编码自 Python PROJECT.md §6.2）。
- Produces: `ICON_TO_SCHOOL map[int32]int32`, `SkillsForSchool(school int32, level uint32) []uint32`, `PlayerState.SceneID/PosX/PosY`。

- [ ] **Step 1: 写失败测试** — `TestIconToSchool`: 12 个 icon → 6 门派 + 性别；`TestSkillsForSchool`: 镇国府初始技能组与 Python `_skills_for_school` 一致（抽查 3 个）。
- [ ] **Step 2: 跑测试确认失败** — `go test ./test -run 'TestIconToSchool|TestSkillsForSchool' -count=1` FAIL。
- [ ] **Step 3: 实现** — state.go 加字段；school.go 硬编码 ICON_TO_SCHOOL（10001/2=1,10011/12=2,10007/8=3,10005/6=4,10009/10=5,10003/4=6）与 SkillsForSchool。
- [ ] **Step 4: 跑测试通过** — 同上 PASS。
- [ ] **Step 5: 提交** — `git add state.go school.go test/school_test.go && git commit -m "M2: PlayerState 场景坐标 + 门派反查与初始技能"`

### Task 5: pid=66 真建号 + 进图全量下发（M2）

**Files:**
- Modify: `login.go`（new_uid 分支、sendEnterGame）
- Test: `test/server_test.go`（进图回环）

**Interfaces:**
- Consumes: `SkillsForSchool`, `SavePlayer`, `Build*` 帧构造器，`BuildMenu`/`BuildNPC`（M3 提供，本任务先跳过 NPC 推送或留空）。
- Produces: `new_uid` 回 271 + 273，新 UID 文件落盘；`sendEnterGame` 完整帧序列。

- [ ] **Step 1: 写失败测试** — `TestNewUIDCreatesCharacter`: 发 pid=66 `[icon=10001][unk=0][name="测试号"]`，断言 271/273，players 目录有新文件且 School=1/SceneID=1002/Pos=(483,330)。`TestEnterGameFrameOrder`: 回环断言帧序 270→28→284→290→17→284→82→495→491→300→472（无 29；497/293 有技能时插在 82 前）。
- [ ] **Step 2: 跑测试确认失败** — FAIL（现仅三连）。
- [ ] **Step 3: 实现** — new_uid 读参、反查门派、生成技能、UID=max+1、落盘、回 271/273；sendEnterGame 按 §5.2 与 §7 决议扩展，境界校正 + skills 恢复。
- [ ] **Step 4: 跑测试通过** — PASS。
- [ ] **Step 5: 提交** — `git add login.go test/server_test.go && git commit -m "M2: 真建号落盘 + 进图全量下发"`

### Task 6: npcs.json embed + NPC 推送与菜单（M3）

**Files:**
- Create: `npcs.go`
- Modify: `handlers/fight.go`（NPC 菜单 fight 入口暂留骨架）
- Test: `test/npc_test.go`

**Interfaces:**
- Consumes: `embed/data/npcs.json`（276 NPC/40 场景索引）、`PlayerState.SceneID`。
- Produces: `PushSceneNPCs(sess, sceneID)`, `NPCMenuFor(name, info) (title string, options []MenuOption, actions []MenuAction)`, `TELEPORT_DESTS`。

- [ ] **Step 1: 写失败测试** — `TestNPCDataLoad`: 276 NPC/40 场景；`TestPushSceneNPCs`: 场景 1002 推送含 `add_npc(16)` + `name_title_color(21)` 金名；`TestNPCMenuTeleportQuest`: 铁匠菜单含斩妖任务项。
- [ ] **Step 2: 跑测试确认失败** — FAIL。
- [ ] **Step 3: 实现** — npcs.go 加载 embed JSON 建索引；PushSceneNPCs 按场景推 NPC；NPCMenuFor 支持 teleport/talk/quest_accept/quest_finish；36→326、331→分派接线。
- [ ] **Step 4: 跑测试通过** — PASS。
- [ ] **Step 5: 提交** — `git add npcs.go handlers/fight.go test/npc_test.go && git commit -m "M3: NPC 推送 + 菜单分派"`

### Task 7: 任务链与移动/传送（M3）

**Files:**
- Modify: `handlers/fight.go`（任务 handler 入口）、`login.go`（任务初始化）、`scene.go`（移动广播）
- Test: `test/quest_test.go`

**Interfaces:**
- Consumes: `tasks.json` 中 `zhixian_zyM001` 的 exp/name；`NPCMenuFor` 的 quest actions。
- Produces: 488 接任务（spawn 斩妖怪 + 467/482）、489 交任务（470/469 + grant_exp）、移动 37/498 落库 + 广播、传送后重推 NPC。

- [ ] **Step 1: 写失败测试** — `TestQuestAcceptFinish`: 488 接斩妖任务 → zhanmo kills=0/need=5；杀 5 怪后 489 → 470/469 + 玩家 exp 增加；未杀够时提示。`TestMoveAndTeleport`: 37 移动后同场景 actor 收到广播且坐标落库；菜单传送 → 场景切换 + NPC 重推。
- [ ] **Step 2: 跑测试确认失败** — FAIL。
- [ ] **Step 3: 实现** — 任务状态放 PlayerState；488/489 handler；移动/传送接线；经验升级（≥exp_next 则 level++、jingjie 校正）。
- [ ] **Step 4: 跑测试通过** — PASS。
- [ ] **Step 5: 提交** — `git add handlers/fight.go login.go scene.go test/quest_test.go && git commit -m "M3: 斩妖任务链 + 移动传送"`

### Task 8: fightbuilder 命令流（M4.1/M4.2）

**Files:**
- Create: `fightbuilder/builder.go`, `fightbuilder/seqcheck.go`
- Test: `fightbuilder/builder_test.go`, `fightbuilder/seqcheck_test.go`

**Interfaces:**
- Consumes: Python `wire_builder.py` / `fight_seq_check.py` 规则（W1-W7, S/K/P/T/I）。
- Produces: `WireBuilder` 类型（Cast/Damage/Heal/Mana/Addon/Die/Build）；`CheckSeq(cmds [][]interface{}) error`。

- [ ] **Step 1: 写失败测试** — 移植 Python 的 20+ WireBuilder 断言（无 cast 报错、die 需要负伤害、heal 必须配百分比、同组重复 addon 报错、20 唯一）+ 40+ seqcheck 断言。
- [ ] **Step 2: 跑测试确认失败** — FAIL（包不存在）。
- [ ] **Step 3: 实现** — 按 Python 源码逐条移植 Go 版；`Build()` 产出 `[][]interface{}` 命令流。
- [ ] **Step 4: 跑测试通过** — PASS。
- [ ] **Step 5: 提交** — `git add fightbuilder/ && git commit -m "M4: WireBuilder + 序列守卫移植"`

### Task 9: fightflow 四入口 + 325 接线（M4.3/M4.4/M4.5）

**Files:**
- Create: `fightflow.go`
- Modify: `handlers/fight.go`（注册 325）
- Test: `test/fight_test.go`

**Interfaces:**
- Consumes: `fightbuilder.WireBuilder`, `EvalExpr`, `skills_data.json`, `NPCMenuFor` 的 zhanmo_fight action。
- Produces: `StartFight(uid, enemyIDs)`, `DoTurn(cmd)`, `RoundTail()`, `FinishFight()`；325 指令入口；敌方 6 怪硬编码。

- [ ] **Step 1: 写失败测试** — `TestFightFullTurn`: 开战→发 325 指令→回合推进（19/20 各一次、回合号唯一）→杀怪→结束回城；`TestZhanmoKillCounts`: 杀 5 怪后 quest kills=5。`TestNoDoubleBoutEnd`: 5 怪反击不发多余 20。
- [ ] **Step 2: 跑测试确认失败** — FAIL（RegisterFightHandlers 空）。
- [ ] **Step 3: 实现** — fightflow.go 四入口；敌方 6 怪；325 玩家指令→DoTurn→RoundTail→下一回合；技能伤害从 skills_data.json 取公式 + EvalExpr + 111 效果表。
- [ ] **Step 4: 跑测试通过** — PASS。
- [ ] **Step 5: 提交** — `git add fightflow.go handlers/fight.go test/fight_test.go && git commit -m "M4: 战斗四入口 + 325 指令 + 斩妖闭环"`

### Task 10: 全量回归 + 真机验收（收尾）

**Files:** 无新增（记账）
- [ ] **Step 1: 全量测试** — `go build ./... && go vet ./... && gofmt -l` 空；`go test ./... -count=1` 全绿；`go test ./... -count=10` 全绿（无 cgo 的 -race 替代）。
- [ ] **Step 2: 真机验收** — 用户协调切 19800；启动 Go 服务 + fsresd + fsrunner；走 注册→建号→进图→点铁匠接斩妖→点斩妖怪打一场→交任务升级；截图/日志存 `tmp/`。
- [ ] **Step 3: 交接记账** — 在 `.superpowers/sdd/progress.md` 追加本轮记录（commit 序列、真机结果、M5/M6 延后项）；更新设计文档状态为"已实现最小闭环"。
- [ ] **Step 4: 提交** — `git add .superpowers/sdd/progress.md docs/... && git commit -m "docs: 内容链最小闭环完成记账"`

---

## Self-Review（writing-plans 要求，已在写作时完成）

- **Spec coverage**：§5 的 M1-M4 及 §7 决议 1-6 均落到 Task 1-9；真机验收 Task 10；延后项 §8 明确不在本计划。
- **Step scan**：每个 Step 单一可检查结果；无 TBD/占位。
- **Type consistency**：`SkillsForSchool(school int32, level uint32) []uint32`、`PushSceneNPCs(sess, sceneID)`、`WireBuilder` 方法名在 Task 4/6/8/9 一致。
- **Review Focus**：5 个风险各有 Task 守卫（见上）。
- **Proportion**：计划约为设计稿的 2 倍，含接口签名与测试名，未写完整代码体。
