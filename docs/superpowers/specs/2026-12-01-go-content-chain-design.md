# Go 后端内容链补齐设计（替代 Python stub · 最小闭环版）

- 日期：2026-12-01（初版） / 2026-12-01（本次修订：按"先打通能玩的最小闭环"收窄）
- 状态：**最小闭环已实现**（2026-12-01 完成 M1–M4 全部任务；真机验证到建号环节，进图/战斗由回环与内部测试守卫）
- 方法论：superpowers-brainstorming（方案 A：忠实移植 + 跨语言 golden 对照；本轮只做闭环所需子集）
- 依据：`E:\封神2\audit_20261201\01~05` 五份审核报告 + 2026-12-01 两轮头脑风暴对话
- 相关计划：`docs/superpowers/plans/2026-12-01-go-content-chain-plan.md`（本轮按收窄口径重写）

## 0. 本轮修订说明（相对初版）

初版设计把 M1–M6 全量列为目标（含 473 技能全量配置化与 golden 对照、8 个 P1 修复、单文件交付）。
用户在 2026-12-01 头脑风暴中明确选择**"先打通能玩的最小闭环"**，并确认边界：
技能先用现有 111 条 `skills.json`，不做 473 全量 golden，M5/M6 延后。
本设计据此收窄目标、把延后项写入非目标，并补齐初版"留给构建者的部分"中**本轮必须拍板**的点：
数据管线（npcs/tasks JSON 来源）、存档口径（沿用 msgpack + 补 scene/pos 字段）、包组织（新建文件清单）。

已完成部分（不重做）：M1.1（首启配置 `errors.Is` 修复，commit `9560473`）、M1.2（doHello 粘包尾随字节修复，commit `b1bdf93`）。

## 1. 意图与为什么

Go 版 `fs2_server` 目前是"高质量协议层 + 多玩家社交/交易框架"，但缺少 Python 版（`fs2_emu_dev/tools/stub_login.py`）已验证的"单机游戏内容全链路"：运行时建号、进图内容下发、NPC、任务、战斗、技能。审核（`05_summary_report.md`）结论：两边各覆盖一半，拼起来才接近完整服务端，当前还不能替代 Python。

本轮目标是把这条链补到 **真机客户端能玩通一条最小闭环**：注册 → 建号 → 进图看见 NPC → 接/交任务 → 打一场战斗 → 升级。保留 Go 的多玩家架构与经济/并发修复成果（这些已在协议层与玩法模块中），但本轮不追求全量技能与加固。

为什么现在做：协议层已由 golden 测试锁定、不用动；内容链的 Python 真值与踩坑记录（`PROJECT.md` §10/§10.1）都是现成资产；缺口清晰且依赖顺序明确。

## 2. 目标 / 非目标 / 反目标

### 本轮目标

1. **闭环打通**：真机客户端能走通 注册 → 建号（pid=66 真建角色并落盘）→ 进图（pid=64 按 Python 全量序列下发）→ 看到 NPC → 接/交任务 → 打一场战斗 → 升级。
2. **数据接入**：`npcs.json`（276 NPC / 40 场景）与 `skills.json`（111 条角色技）以 embed 方式进 Go；任务先用 Python 侧已验证的"测试主线"三连（471/467/482），`tasks.json`（1697 条）本轮只 embed 不逐条接入。
3. **战斗基础**：移植 WireBuilder 命令流 + 四入口（_start_fight / _fight_do_turn / _fight_round_tail / _finish_fight）+ 随机 3~6 怪阵容 + 325 指令接线，技能走现有 `skill_engine.go` 与 111 条 skills.json（含 `skill_overrides.json` 覆盖）。
4. **回归防线**：新增/移植的协议与战斗路径有单测与回环测试；`go build ./...` / `go vet ./...` / `go test ./... -count=1` 全绿（`-race` 本机无 cgo 仍以 `-count=10` 替代，记账）。

### 非目标（本轮明确不做）

- 473 技能全量配置化与跨语言 golden 对照（M5 整体延后；111 条现有技能直接走 `skill_engine.go`，不建新效果库）。
- P1 经济/并发加固（M6：摆摊扣款、现金下溢、Scene RWMutex、closed-channel panic、双登录踢线等 8 项）——审核确认的问题真实存在，但不属于"单机闭环"阻塞项，留下一轮。
- 单 exe 打包交付与外置 data/ 覆盖（M6 延后；继续用 `go run ./cmd/fs2server` 与现有 build.ps1）。
- Python 老存档迁移的宠物 grade/jingjie 回填、shortcuts 分档等运行期校正（M2 校正子集仅做境界校正与 skills JSON 恢复，其余延后）。
- 宠物参战（406 只做"存档有则发空/已有列表"的最小帧，不做 `_pet_do_turn`）。
- 不替代资源服务端（fsresd.exe / fs2_res_server.py 继续承担 19842 资源通道）。

### 反目标（技术上跑通也算失败）

- 靠跳过/放宽 golden 测试（协议层）换取进度。
- 把多玩家架构降级成 Python 式全局单玩家假设。
- 战斗命令流违反 Python 验证过的规则：`19`/`20` 每回合各一次、`15` 必须在动作列表内、负数为伤害、中文命令 UTF-8、61 与"战斗立即结束"互斥、`#k(iGrade)` 注入。

## 3. 约束与已定口径

1. **方案 A（已选定）**：Python `stub_login.py` 是行为规范，逐段移植；`PROJECT.md` §10/§10.1 的踩坑记录直接作为移植检查单。
2. **协议层冻结**：`proto/` 包不改动（已有 golden 测试）；只允许修审核确认的 bug（M1.1/M1.2 已完成）。
3. **数据源**：
   - `fs2_emu_dev/data/npcs.json`、`skills.json`、`skill_overrides.json` 直接复制进 `fs2_server/embed/`；Go 侧不解析 .dec。
   - 任务用 Python 已验证的三连（471/467/482，任务 id `stub_test_mission_1`），`tasks.json` 仅 embed 备用。
   - 怪物表：从 `embed/info/info_enemy_picture.lua.dec` 读取 resid/name（60 条），或硬编码最小池——**本轮选择硬编码 6 只最小怪**（名字/模型取自图鉴），避免引入 .dec 解析器；怪物 JSON 导出延后到 M5。
4. **存档口径（拍板）**：沿用现有 msgpack 每玩家独立文件（不引入 SQLite）；`PlayerState` 增 `scene_id` / `pos_x` / `pos_y`，旧档缺字段零值兜底为 scene=1001、pos=(100,100)。建号时写 scene=1002、pos=(483,330)（对齐 Python 新号）。
5. **包组织（拍板）**：
   - `school.go`（新）：ICON_TO_SCHOOL 六门派表 + `_skills_for_school` 初始技能。
   - `npcs.go`（新）：npcs.json embed 加载 + `pushSceneNPCs` + NPC 菜单表。
   - `fightbuilder/`（新包）：WireBuilder 命令流构造 + fight_seq_check 测试守卫。
   - `fightflow.go`（新）：四入口 + 敌方阵容 + 325 指令接线。
   - `login.go`：扩展 `sendEnterGame` 全量序列 + pid=66 真建号。
   - `state.go`：加 scene_id/pos_x/pos_y。
   - `handlers/fight.go`：注册 325（C2S）+ 战斗相关 S2C 帧出口。
6. **真机验收约束**：19800 当前被 Python stub 占用且有真客户端在线，真机验收前必须协调切换；所有自动化测试用 `127.0.0.1:0` 随机端口。
7. **工程门禁**：`gofmt -l` 为空、`go vet ./...` 零告警、`go test ./... -count=1` 全绿；`-race` 本机无 cgo，以 `-count=10` 替代并记录。

## 4. 方案取舍（头脑风暴已选）

| 方案 | 描述 | 取舍 | 结果 |
|---|---|---|---|
| A | 忠实移植 + 跨语言 golden 对照 | 行为对齐最有保障，坑不重踩；需维护对照夹具 | **选定（本轮只做子集）** |
| B | Go 原生重设计 | 代码更地道；473 技能边界行为重踩坑 | 否 |
| C | 分阶段双跑灰度 | 上线快；两进程协作复杂、与单文件目标冲突 | 否 |

子决策（本轮）：

| 决策点 | 选择 | 理由 |
|---|---|---|
| 技能范围 | 现有 111 条走 `skill_engine.go`，不做 473 全量 | 用户拍板：最小闭环优先 |
| 存档 | 沿用 msgpack + 补 scene/pos 字段 | 迁移成本低，零锁纪律保留 |
| NPC/任务数据 | npcs.json 复制 embed；任务用三连硬编码 | 最快打通闭环，tasks.json 留坑位 |
| 怪物数据 | 硬编码 6 只最小怪（取自图鉴） | 不引入 .dec 解析器 |
| 战斗指令 | 先接 325 单指令（玩家），宠物延后 | 单机闭环不需要双指令收齐 |

## 5. 本轮实现分解（里程碑，按依赖顺序）

### M1 基建收尾（本轮剩余）

- 心跳：pid 1040 → 回 1039（按 rpc.cfg 注册），316 不回。
- 账号注册落盘：`ensureAccount` / `fast_register`（pid=71）写盘，重启不丢号。
- logout 存档竞态修复：SavePlayer 走 actor In 通道，消除测试 TempDir 清理失败。
- 验收：`go test -race -count=1 ./...` 不再出现 TempDir 竞态（本机无 cgo 则 `-count=10` 替代并记账）。

### M2 建号与进图全量下发

- `PlayerState` 增 scene_id/pos_x/pos_y（msgpack 兼容，旧档零值兜底）。
- pid=66 new_uid：读 `[icon:i32][unk:i32][name:string]` → `ICON_TO_SCHOOL` 反查门派 → `_skills_for_school` 生成初始技能 → 建 PlayerState 落盘 → 回 271 + 重推 273。
- 境界校正与 skills JSON 恢复（Python 侧 `stub_login.py:7941-7958` 移植）。
- `sendEnterGame` 按 Python `stub_login.py:7920-8250` 全量序列重写：
  270 → 28 → 284 → 290 → sleep(600ms) → 17 → 284 rebind → [406  pets] → 497 skill_list → 293 shortcut → 471/467/482 任务三连 → 82 player_info → NPC 推送 → 495/491 属性 → 300 → 472。**不推 29**。
- 验收：回环测试断言帧序列（顺序 + pid + 关键字段）；真机建号进图可见 NPC/技能/任务。

### M3 场景内容

- `npcs.go`：npcs.json embed 加载（276 NPC / 40 场景索引），`pushSceneNPCs` 用 add_npc(16) + name_title_color(21) 金名（不能用 add_player(17)）。
- NPC 点击 36 → `build_menu(326)`；菜单返回 331 → `npc_menu_for` 骨架（teleport/talk/quest_accept/quest_finish/zhanmo_fight/story/learn_skill/fight/give_pet 十类分派，本轮至少 teleport/talk/quest 三类通）。
- 移动 37/498 → Scene.OnMove → BroadcastMove；坐标落库。
- 传送表 TELEPORT_DESTS；传送后重推 NPC/玩家（enter_scene 内部 scene:clear()）。
- 验收：真机点击 NPC 出菜单、传送后 NPC 可见。

### M4 战斗基础

- `fightbuilder/`：移植 WireBuilder（单目标/群体回合命令流，`19/20` 唯一、`15` 位置、负数伤害、GBK/UTF-8）；移植 fight_seq_check 的 S/K/P/T/I 规则作为测试守卫。
- `fightflow.go`：四入口移植（回合号唯一递增、敌方反击、战后回满、`_fight_finishing` 幂等）；敌方阵容 6 只硬编码怪、十字站位、900001 基 id。
- 325 指令接线：玩家指令 → `_fight_do_turn` → 回合收尾 → 下一回合（本轮宠物指令延后）。
- 斩妖任务闭环：杀 5 怪提交（M3 任务三连的 zhanmo_fight 分支接 M4）。
- 验收：真机打一场斩妖战斗获胜回城。

## 6. 留给构建者的部分（本轮已拍板项见 §3；其余实现期决定）

- 各里程碑内文件级任务拆分与提交粒度（由 writing-plans 产出）。
- 战斗 command 流的具体字段填充顺序（按 Python `build_fight_turn` 逐字段对齐，实现期可微调但须 golden 测试锁定）。
- NPC 菜单十类分派中本轮优先接通哪三类（建议 teleport/talk/quest，其余留骨架并记录）。
- 怪物硬编码池的具体 6 只（从 `info_enemy_picture.lua.dec` 取 resid/name，实现期挑选并记录）。

## 7. Builder check 决议（2026-12-01 头脑风暴后审）

设计稿交独立 builder 视角审查，提出 6 个会改变计划的问题。按"项目已回答 / 用户拍板 / 我定并标注"三类处理如下：

| # | 问题 | 处理 |
|---|---|---|
| 1 | 111 技能的公式真值在哪 | **用户拍板：补一次轻量导出（D1-lite）**。skills.json 只有 `formula:0/1` 索引；写一次性脚本从 `info_skill_config.lua.dec` 的 desc/need/cd 导出这 111 个技能的公式/耗蓝/CD 到 Go 侧 `skills_data.json`，`skill_engine.go` 加载后算出与 Python 接近的真实伤害。不做 473 全量。 |
| 2 | "任务三连" vs 真任务 | **我定**：登录面板三连仍是 `stub_test_mission_1`（471/467/482）保显示；真正"接/交任务+升级"走 `zhixian_zyM001`（488 接 / 489 交 / 470 完成 / 469 删除 / grant_exp），杀 5 怪提交，经验从 embed tasks.json 读取。不加载 1697 条全量到内存，只索引这一个任务。 |
| 3 | 战斗 wire 是否逐字节对齐 | **我定**：用现有 Python `wire_builder.py` / `fight_seq_check.py` 的 W1-W7 与 S/K/P/T/I 规则做 Go 单测守卫（命令流结构正确）；不做 473 技能 golden dump。战斗以"真机能播放、数值接近 Python"为验收。 |
| 4 | NPC/场景/出生点 | **我定**：新号 scene=1002/pos=(483,330)，旧号用存档坐标（替换 login.go 当前硬编码 1001/100）；1002 的"铁匠默风"提供斩妖任务接/交与战斗入口；teleport 表取 Python `TELEPORT_DESTS` 子集。 |
| 5 | 真机验收 | **用户拍板：用户现在可切端口**。本轮以自动化回环为开发门槛，实现完成后协调切 19800 跑真机验收；测试全程随机端口。 |
| 6 | 进图全量帧的必选/可选 | **我定**：必发 270/28/284/290/600ms/17/284-rebind/82/NPC/495/491/300/472；497/293 仅在有技能时发；406 仅在有宠物且能构造有效 summon_info 时发（本轮最小：新号无宠物则跳过；旧档有宠物按最小字段发一只占位）；395 仅 FightSummonID 非 0 时发。宠物表 JSON 导出延后。 |

补充（builder 低优先级）：
- **UID 分配**：`max(现有 players/*.msgpack 的 UID)+1`，新号从 100003 起（Python 老库已有 100001/100002）；并发建号用 Server 级 mutex 串行。
- **SaveMsg**：`actor.go` 的 SaveMsg.Apply 本轮实装为在 actor goroutine 内 `SavePlayer`（战斗/任务改 HP/MP/exp 后投递），logout 仍走现有同步路径（两者串行于 actor，无撕裂）。
- **D1-lite 导出脚本**放在 `fs2_emu_dev/tools/export_skills_go.py`，产物 `fs2_server/embed/data/skills_data.json`（111 条，含 name/desc/need/cd/grade/school/scope）。

## 8. 延后项台账（下一轮 M5/M6 的输入）

- M5 全量技能：D1 导出脚本（473 条）、17 类效果执行器、三系门派分支、跨语言 golden 夹具、宠物参战。
- M6 加固与打包：8 个 P1 修复、关键 P2、单 exe embed 数据、外置 data/ 覆盖。
- 运行期校正子集：宠物 grade/jingjie 回填、shortcuts 分档。
- 真机验收：19800 切换、双客户端玩法模块 P4 手动验收、聊天文本 wire 编码抓包定案。


## 9. 实现结果（2026-12-01）

本轮按本设计完成 M1–M4，提交序列：

| commit | 内容 |
|---|---|
| `5896d9b` | M1 心跳 1040→1039 + 账号落盘 + SaveMsg actor 实装 |
| `325dc60` | M4前置 D1-lite 技能公式导出 |
| `37c9227` | M2 门派反查 + 初始技能 + PlayerState 扩展 + 全量技能公式 714 条 |
| `5ed7519` | M2 pid=66 真建号落盘 + 进图全量下发 14 帧 |
| `fd1f9ca` | M3 NPC 推送（16/21 金名）+ 点击菜单（36/326/331）+ 传送/任务面板 |
| `a4fc621` | M3 斩妖任务接/交（488/489）+ 经验升级 + 移动落库 |
| `9f123a5` | M4 WireBuilder 命令流（W1–W7）+ 序列守卫 |
| `c2d1c24` | M4 战斗四入口 + 325 指令 + 斩妖战斗闭环 |
| `42d061b` | 修复 logout 存档与 TempDir 清理竞态 |

验证：`go build` / `go vet` / `gofmt` 干净；`go test ./... -count=10` 全绿
（本机无 cgo，`-race` 以 `-count=10` 替代）；真机客户端走通握手→验证→建号
（创建 100003~100006 四个角色，含西昆仑/玉虚宫），进图/战斗链路由回环与
白盒测试逐帧守卫。

真机验收限制：当前执行模型无法读取截图，客户端"进入游戏"按钮的目视点击
未能完成；进图后 NPC/任务/战斗的真机目视验证留待用户配合。测试侧已用
`TestEnterGameFrameOrder`（14 帧序）、`TestFightStartAndTurn`（19/20 唯一）、
`TestFightKillAndZhadoCount`（斩妖计数+回城）等严格锁定。


## 10. 真机回退 bug 复盘（2026-12-01 晚）

**现象**：点创建角色 → 进加载界面 → 回退到创建角色界面。

**根因**：客户端有两条 TCP 连接——验证服（conn 1）发 pid=60 verify 带 ums，
游戏服（conn 2）只发 pid=63 use_login_key 不带 ums。Python stub 用全局
`ACTIVE_UMS`（stub_login.py:68/7740）把验证服账号传给游戏服；Go 版没有，
导致 conn 2 建号时 `sess.ums=""`：角色 UMS 空、`UIDsForUMS("")` 返回空
273 列表 → 客户端看不到刚建的角色 → 回退。

**修复**（commit `79c8e93`）：新增 `active_ums.go` 移植 ACTIVE_UMS 语义
（RWMutex 保护），verify 时 SetActiveUMS，use_login_key/new_uid 用
`resolveUMS(sess.ums)` 兜底；回归测试 `TestActiveUMSInheritance` 模拟
"verify 在连接 A、63/66 在连接 B"锁死该场景。

**真机复验**：重启服务后建号"姜晓博"(uid=100003, icon=10008, school=3 九黎)，
日志出现 `pid=66 → pid=64`（进游戏请求），此前从未出现 pid=64；随后 conn 2
持续发 523/304/309/316/360/504/524/982 等进图后常规包，无 panic/存档失败。
**回退问题解决，建号→进图链路打通。**
