# Go 后端内容链补齐设计（替代 Python stub）

- 日期：2026-12-01
- 状态：待批准（评审者检查已过，4 个问题中 2 个由用户拍板，2 个由作者定并标注）
- 方法论：superpowers-brainstorming（方案 A：忠实移植 + 跨语言 golden 对照）
- 依据：`E:\封神2\audit_20261201\01~05` 五份审核报告 + 2026-12-01 头脑风暴对话

## 1. 意图与为什么

Go 版 `fs2_server` 目前是"高质量协议层 + 多玩家社交/交易框架"，但缺少 Python 版（`fs2_emu_dev/tools/stub_login.py`）已验证的"单机游戏内容全链路"：运行时建号、进图内容下发、NPC、任务、战斗、技能。目标是把这条链补齐到 **比 Python 更健全**（多玩家架构保留、并发/经济缺陷修掉），让 Python stub 退役，Go 后端以单文件形态随处运行。

为什么现在做：审核已确认 Go 协议层不用动（golden 测试锁定），缺口清晰且相互依赖关系明确；Python 侧数据（skills.json 等）和踩坑记录都是现成资产。

## 2. 目标 / 非目标 / 反目标

### 目标

1. **登录流程打通**：真机客户端能完整走通 注册 → 建号（pid=66 真实建角色并落盘）→ 进图（pid=64 全量内容下发）→ 看到 NPC → 接/交任务 → 打一场战斗 → 升级。
2. **473 个技能全部接入 Go 新引擎**（角色 182 / 宠物 224 / 通用 67），配置源用 Python 侧已整理的 `data/skills.json`（含 `skill_overrides.json`），行为与 Python 引擎对齐（golden 对照逐个验证）。
3. **比 Python 更健全**：修复审核发现的 8 个 P1 缺陷（摆摊不扣款、现金下溢、Scene 并发、closed-channel panic、logout 存档竞态、双登录、doHello 粘包、投票参数越界）及关键 P2（场景未注册、心跳缺失等）；`go test -race ./...` 全绿。
4. **随处运行**：单 exe（go:embed 内嵌全部数据与配置），首次启动自动生成默认配置，无外部依赖（角色存档写工作目录）。

### 非目标

- 不做 Python 也没有的新玩法内容（世界/私聊/帮派频道路由、交易行完整翻页闭环、query_friend 详情——审核 P3 项，留待后续）。
- 不重设计 Go 的 actor/World 架构（保留现有零锁纪律，只做 P1 修复要求的局部加锁）。
- 不替代资源服务端（fsresd.exe / fs2_res_server.py 继续承担 19842 资源通道）。
- 不强制跨平台（Windows x64 为交付目标；Linux 交叉编译作为构建脚本可选输出，不作为验收项）。

### 反目标（技术上跑通也算失败）

- 技能伤害、命令流字节与 Python 输出不一致（golden 对照不过就放行）。
- 靠放宽或跳过 golden 测试换取进度。
- 经济复制漏洞、并发崩溃以"低概率"为由不修。
- 单机化回退（把多玩家架构降级成 Python 式全局单玩家假设）。

## 3. 约束

1. **方案 A（已选定）**：Python `stub_login.py` 是行为规范，逐段移植；Python 踩坑记录（PROJECT.md §10：hero_prop 先于 290、600ms 客户端建缓存、不推 goto(29)、19/20 每回合一次、61 与"战斗立即结束"互斥、`#k(iGrade)` 注入等）直接作为移植检查单。
2. **数据源**：`fs2_emu_dev/data/skills.json`（111 条，仅角色技）与 `skill_overrides.json` 直接复制；其余 362 个技能（含全部宠物技）的数值在 `info_skill_config.lua.dec` 的 desc 公式里，需补一次性导出（见 M5-D1）；`npcs.json`（276 NPC/40 场景）、`tasks.json`（1697 任务）直接复制进 Go 侧 `embed/`；宠物（info_summon_prop，117 条）与怪物（info_enemy_picture，60 条）同样一次性导出 JSON（Go 不做 .dec 解密）。
3. **Python 只作测试参照物**：跨语言 golden 夹具运行时需要 Python，但交付物不依赖 Python。
4. **协议层冻结**：proto/ 包不改动（已有 golden 测试）；只允许修审核确认的 bug（如 forbid 正则跳过属预期行为，不改）。
5. **工程门禁**：`go vet` 零告警、`gofmt -l` 为空（顺手修掉现存 15 个未格式化文件）、`go test -race ./...` 全绿。

## 4. 备选方案（已在对话中选定）

| 方案 | 描述 | 取舍 | 结果 |
|---|---|---|---|
| A | 忠实移植 + 跨语言 golden 对照 | 行为对齐最有保障，坑不重踩；需维护对照夹具 | **选定** |
| A-技能架构 | 全量配置化：473 条全部生成配置进 Go 新引擎，17 类效果移植为引擎内效果库（评审后用户拍板） | 消灭双轨，符合"全部接入新引擎"；比双轨移植工作量大约三成 | **选定** |
| A-存档口径 | Python 老存档迁移 + 运行期校正都做（评审后用户拍板） | 老玩家无缝迁移；M2 工作量约增一成 | **选定** |
| B | Go 原生重设计 | 代码更地道；473 技能边界行为重踩坑 | 否 |
| C | 分阶段双跑灰度 | 上线快；两进程协作复杂、与单文件目标冲突 | 否 |

数据源子决策：技能配置直接复用 `data/skills.json`（用户已确认），不从 .dec 重新解析。

## 5. 已定的构建部分（里程碑）

依赖顺序排列，每个里程碑完成即可独立验证：

### M1 基建修复（先行，都是小改动）
- `cmd/fs2server/main.go`：`os.IsNotExist` → `errors.Is(err, fs.ErrNotExist)`，首次启动自动生成默认 server.ini。
- `server.go` doHello：保留粘包尾随字节（`sess.buf = sess.buf[8+total:]`，修 P1-7）。
- 心跳：1040 → 1039；timeframe 316 保持不回。
- 账号/注册落盘：ensureAccount 与 fast_register（pid=71）写入持久化（SQLite 或沿用 msgpack 均可，构建者定，但重启必须不丢号）。
- 测试基建：logout 存档改同步或测试显式停 actor，消除 TempDir 竞态。

### M2 登录链路补齐（含老存档迁移与校正，用户已拍板）
- pid=66 new_uid：icon→门派反查（ICON_TO_SCHOOL 六门派表移植）→ 按门派生成初始技能 → 建角色落盘 → 回 271 + 重推 273。
- pid=64 进游戏全量下发（对照 stub_login.py:7920-8250）：270 + enter_scene(28) + hero_prop(284) + player_detail(290) + sleep(600ms) + add_player(17) + 宠物栏(406) + 技能列表(497，每组最高级) + shortcut_add_skill(293) + 任务三连(471/467/482) + player_info(82) + NPC 推送 + 属性(495/491) + user_login_finish(300) + mission_login_finish(472)；**不推 29**。
- PlayerState 增加 scene_id / pos_x / pos_y（进图用存档坐标，不再固定 100,100）。
- **运行期存档校正移植**（用户已拍板做）：境界校正（stub_login.py:7941）、宠物 grade/jingjie 回填（:8016）、skills JSON 恢复、shortcuts 分档（:8125）——保证 Python 老存档经 migrate.go 迁入后行为与 Python 一致。
- migrate.go 补 scene_id / pos_x / pos_y 列映射。
- 验收：真机客户端建号进图，技能栏/属性/任务可见；迁移一个 Python 老角色进图无异常。

### M3 场景内容
- npcs.json 接入：场景 NPC 表、`push_scene_npcs`（add_npc(16) + 金色名字，注意不能用 add_player(17)）。
- NPC 点击(36) → 菜单(326) → 菜单返回(331) 十类动作分派（teleport/stove/talk/quest_accept/quest_finish/zhanmo_fight/story/learn_skill/fight/give_pet）。
- 移动接线：37/498 → Scene.OnMove → 广播（BroadcastEnterLeave/BroadcastMove 空实现补齐）；坐标落库。
- 修复 P2-1：登录路径自动注册缺失场景，聊天丢弃分支补日志。
- 传送表 TELEPORT_DESTS。

### M4 战斗框架
- 移植命令流构造器（wire_builder.py → Go）：单目标/群体回合命令流，`19/20` 唯一性、`15` 位置约束、负数伤害、GBK/UTF-8 编码规则全部内置。
- 移植战斗序列校验器（fight_seq_check.py 的 S/K/P/T/I 规则）作为 Go 测试侧守卫，防"卡战斗"回归。
- 四入口移植：_start_fight / _fight_do_turn / _fight_round_tail / _finish_fight（回合号唯一递增点、敌方反击、DOT 时序、战后回满、_fight_finishing 幂等）。
- 敌方阵容：随机 3~6 只、十字站位、900001 基 id。
- 玩家指令 325：玩家+灵兽同回合收齐再结算、30s/300s 兜底。
- 验收：真机打一场斩妖战斗并获胜回城。

### M5 技能全量接入新引擎（架构口径：全量配置化，用户已拍板）

> Python 现状是双轨：111 个走 skills.json 新引擎、362 个走老分类层（skill_effects.py 1147 行 17 类 + skill_mechanics.py 478 行 + stub 内联特判）。Go 侧不做双轨：**473 个全部配置化进新引擎**，老分类层的 17 类效果移植为引擎内的通用效果库。

- **D1 数据管线**（评审发现）：一次性 Python 导出脚本，把 `info_skill_config.lua.dec` 的 desc 公式/耗蓝/CD/AOE/被动解析成结构化条目（复用 skill_formula.py 的解析逻辑），与 skills.json 111 条合并、skill_overrides.json 覆盖，产出**全量 473 条** Go 侧 skills.json；宠物表（info_summon_prop）与怪物表（info_enemy_picture）同一脚本导出。
- **D2 效果库移植**：17 类效果执行器 + skill_mechanics 移植为 Go 引擎的通用效果层（约 2300 行 + stub 内联特判清单化移植）；三系专用逻辑（西昆仑 XK_ADDON_KEY/_xk_tick、九黎蛊/巫/战资源、镇国府怒气）作为效果库的门派分支实现。
- 公式引擎补齐：幂 `^`、一元负号中间结果（对齐 Python eval 语义），`#k(iGrade)` 注入。
- 全量 skills.json 加载进 Go 引擎（embed）。
- 三系专用逻辑移植：西昆仑 14x（风/水/箭组 + XK_ADDON_KEY + _xk_tick DOT）、九黎 13x（蛊/巫/战 + 资源计数）、镇国府 111/112/113（走引擎 + 怒气上限按等级）。
- 状态系统：50/51/52 命令、破甲叠层（上限5）、激怒、灵魂骷髅。
- 宠物参战：_pet_do_turn、蓄力技延后结算、117 宠物属性表（JSON 导出）。
- **跨语言 golden 对照夹具**（评审确认的子项目，非现成工具）：Python 侧 dump 工具**驱动 stub 真实施法路径**（_fight_do_turn 全链路，MockS 骨架扩展为完整 session mock）对 473 技能逐个跑标准回合，输出期望值 JSON（伤害序列、命令流字节、CD/耗蓝）；Go 测试逐个比对。111+362 全部走同一驱动口径，期望值与新配置同源。Python 侧现有 pytest 断言（test_wire_builder 20+ 项、fight_seq_check 40+ 项）移植为 Go 单测。
- 验收：473/473 golden 全绿；Python 现有战斗回归规则在 Go 侧全过；Go 侧不再存在"配置引擎/分类执行"双轨。

### M6 加固与打包交付
- P1 修复：摆摊买家扣款+回滚（P1-1）、交易现金下溢防护（P1-2）、Scene 加 RWMutex（P1-3）、actor 退出不 close channel（P1-4，推荐方案 a）、logout 存档走 actor In（P1-5）、双登录踢线（P1-6）、投票参数下标（P1-8 改 argInt32(args,1)）。
- 关键 P2：843 搜索下标（P2-4）、Respond 拒绝路径 trade_id（P2-5）、uint64 价格入口校验（P2-9）、战斗模块接线后移除 FightState 空构造（P2-10 随 M4 消解）。
- `go test -race ./...` 全绿；gofmt 全仓格式化。
- 单文件交付：build.ps1 产出单 exe（数据全 embed）；支持外置覆盖（exe 同目录存在 data/ 时优先读外置，便于改表调参）；首次启动自动生成 server.ini。
- 验收：拷贝 exe 到任意空目录双击运行，真机完整走通 M2/M4 验收路径。

## 6. 留给构建者的部分

- 各里程碑内的文件级任务拆分、Go 包组织（尤其三系分支放 skill_engine 包还是根包）。
- golden 期望值 JSON 的具体 schema 与 Python dump 工具的输出格式（驱动口径已定：_fight_do_turn 全链路 + MockS 扩展）。
- 账号持久化在 M1 的具体选型（msgpack 沿用 vs SQLite）。
- PlayerState 扩展字段与迁移工具（migrate.go 需补 scene_id/pos 列映射）的联动改动。
- npcs/tasks/skills 数据的加载层设计（一次性 embed 静态表 vs 启动时解析校验）。
- D1 导出脚本中 info_skill_config 面板副本（info_skill_config_tmp）是否需要导出的确认。
- M4/M5 中的测试文件组织与夹具复用方式。
