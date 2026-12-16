# 主线任务生成器 questgen

`questgen` 把客户端任务表（`fs2_emu_dev/data/tasks.json`，1697 条）里的主线剧情
转成服务端可执行的逐节点配置，产物落在 `embed/data/quests/main_ch{1..4}.json`，
启动时由 `quest_config.go` 的 `mergeQuestShards` 合并进 `quest_config.json`。

## 为什么需要生成器

客户端任务表只有**展示层**信息：任务名、类别（章回）、背景文案、经验/金钱/物品。
「找谁接、打几只、去哪里交」全在客户端 Lua 里写死，服务端拿不到。手工把 300 多个
节点补成可执行配置不现实，所以用固定模板从文案合成步骤：

1. 首步 `talk_npc` = 接取人；末步 `talk_npc` = 交付人；
2. 文案命中「妖/怪/魔/杀/斩/战/斗/击/讨伐/剿」→ 中间插一个 `fight`；
3. 命中「寻/找/取/采/收集/带回/拾」→ 中间插 `collect`；
4. 接取人与交付人不在同一场景且交付人有坐标 → 中间插 `travel`；
5. 都没命中 → 纯对话两步。

## 数据口径

| 项 | 值 |
| --- | --- |
| 客户端主线行数 | 750（category 含「章…回」） |
| 去重后节点 | **324**（键 = 归一后章回 + 任务名） |
| 章回 | 16 个全名，见 `questgen/config.go` |
| 命名 NPC | 276 个（`embed/data/npcs.json`） |

去重键必须带章回名：`【二章二回】妲己怒伤西岐城` 与 `【二章二回】哪咤闹东海`
是两个不同章回；归一化只修括号脏写（`【四章二回]】…`）和多余空格，
**不砍章回名**。

同一剧情往往有多个客户端 id（`jq_newM018` 与 `jq_newM020` 都叫「西岐见闻」）。
基准 id 取 `jq_new` 族里 M 号最小的那条，其余进 `equiv`；服务端合并时会把
`equiv` 里的 id 从基础配置剔除，否则它们会作为「链外的第二份剧情」留在配置里，
造成多个链头、线索乱跳。

## 生成与重生成

```powershell
# 只看统计（不写盘）
go run ./cmd/questgen -stats

# 重新生成全部任务分片（主线 + 支线日常引导 + 活动）
go run ./cmd/questgen -out embed/data/quests -side -event
```

参数：

- `-tasks`：客户端任务表路径（默认 `../fs2_emu_dev/data/tasks.json`）；
- `-npcs`：服务端 NPC 表（默认 `embed/data/npcs.json`）；
- `-base`：已手调的任务配置（默认 `embed/data/quest_config.json`）；
- `-side`：同时写 `side.json`（支线 + 日常 + 引导）；
- `-event`：同时写 `event.json`（节日 / 周末 / 公测庆典）；
- `-mission`：任务脚本文本目录（默认 `../_offline/exported/data/info/mission`）。
  客户端 `tasks.json` 里有 165 条空壳（`zj_*` 传记 76 条、`xuzhang*` 32 条、
  `newbie_jq*` 17 条等，只有 id 没有名字/类别/背景/描述），名字与文案的唯一权威来源
  是这些 `const_task_table` 脚本；`-mission` 只**补空**（缺什么补什么，已有内容不动、
  无名字不新增），补全结果同时喂给支线/传记/挑战的文案抽取。

`-base` 的作用是**保留手调内容**：基础配置里步骤 ≥2 的节点（真实怪物 id、真实坐标、
482 LookNpc 链接）原样搬进分片，只换 prev/next；单步 `talk_npc` 的空壳节点会被
按文案重新合成（否则玩家跑到一整段剧情只有对话、没有目标）。

## 结构约定

- 每章一个分片，章内按（章回顺序，M 号）串链，章尾接下一章链首，末章尾 `next=""`；
- `client_known=true`：这些 id 客户端本地表都有，服务端不能再发 471（整表覆盖会把
  面板奖励显示成 0）；
- 等级门槛按章回 1→50 递增，境界 1→5，写在 `ChapterConfigs()`；
- 任务使者挂载三级回落：文案点名的 NPC（且在该场景存在）→ 该场景 `常规任务` NPC →
  西岐告示牌（321）。324 节点只有 276 个 NPC，所以一个 NPC 会挂多条，
  由 `questsOnNPC` 聚合（最多 5 条，且主线优先于支线、支线优先于日常）。

## side.json：支线 / 日常 / 引导

`kind` 决定任务生命周期，**这是三套不同的结算规则，不要混用**：

| kind | 客户端来源 | 是否串链 | 完成记录 | 次数 |
|---|---|---|---|---|
| `side` | `【支线剧情】`/`【传记】`/`【挑战任务】` | 族内串链（`zhixian_11M001→M002…`） | `CompletedQuests` 永久 | 一次 |
| `daily` | `【日行一善】`/`【赏金任务】`/`【日常任务】`/`【每日随机】` 前缀；`【常规任务】` 且名字以 `[常规` 开头或叫「传闻任务」（带不带方括号都算，`hd_macall_*` 那批不带）；`[常规任务]西岐历练`（半角方括号） | 不串链 | `DailyDone` 只记次数 | `daily_limit=1`，跨天清零 |
| `guide` | `新手指引` | 不串链 | `CompletedQuests` 永久 | 一次 |

不归生成器管的（`OwnedByOtherSystem`）：护送（`cg_hs*`，`escort_config.go` + 万兽护送）、
序章二回（`xuzhang*`，`newbie.go`）、限时副本玩法（`tz_dgtm*` 地宫探秘、`tz_sjz*` 十绝阵）。
被接管的任务若让生成器重写，473 面板会丢奖励文案，护送流程也会挂。

两个必须注意的口径：

1. **同族同名折叠**：`cg_mrsjM001–M009` 全叫「[随机]大侠风范」、`cg_smllM003/M0031`
   全叫「[常规-师门]拜访友人」，它们是等级档/变体，不是连续九环。按「族 + 名字」
   折成一条，其余 id 写进 `equiv`（服务端加载时把这些 id 从配置里剔除）。
2. **日常不进 `CompletedQuests`**：写进去玩家第二天就再也接不到；日常链的前置判定
   是「今天做过」，靠 `DailyQuestUsed`。
3. **条件类日常**：`【升级推荐】`（`cg_mrtj`/`cg_fs2tj`/`cg_fs2tj1`/`cg_fs2zd`）与阵法修炼
   （6 个 `cg_*zf` 折成 `cg_zf`）不是剧情，步骤用 `daily_done`（当天完成 N 条日常）、
   `daily_kill`（当天胜利 N 场）、`daily_party_kill`（队伍≥2 人的胜利 N 场）。
   模板在 `questgen/side.go` 的 `recommendTemplates`，统一挂卫道（1002）。

## event.json：活动任务

活动任务（`【节日活动】`/`【周末活动】`/`【公测庆典】`）在客户端属于活动页签，
原版靠真实节日时间开放。私服没有运营日历，直接照抄等于把这些内容永久锁死，
所以本项目自定两档窗口（**不是客户端数据**）：

- `event_kind=weekend`：周六、周日全天开放（【周末活动】原意如此）；
- `event_kind=rotate`：`ISO 周号 % event_cycle == event_slot` 时开放。生成时按组名排序，
  **每周开 3 组**（`EventPerWeek=3`），29 个历史节日组摊成 10 周一轮。

活动按可重复任务结算（记 `DailyDone`，不写永久完成），所以下一个窗口还能再做一次。

## 回归

- `go test ./questgen`：抽取 / 步骤合成 / 章回配置 / 分片生成 / 日常与活动抽取；
- `go test ./ -run TestMainQuestChainPlayable`：把 324 节从头到尾真跑一遍接/交；
- `go test ./ -run TestMainline`：链结构（链头唯一、prev/next 双向、步骤可执行、
  等级曲线铺开）；
- `go test ./ -run "TestSide|TestDaily|TestGuide|TestEvent"`：支线逐族串跑、日常跨天重置、
  引导一次性、活动窗口。

改客户端表或改生成规则后，必须重跑「生成 + 上面几条」，并确认节点数仍是
主线 324 / 支线 182（含传记 76 + 挑战 14）/ 日常 93 / 引导 43 / 活动 91（变了先查去重与折叠口径）。





## 主线经验补平（2026-12-13）

客户端任务表里「【四章二回】姜子牙一上昆仑」起的四个章回（四章二/三/四/五回）
共 38 个主线节点，`exp`/`money`/`items` 全为 0 —— 导出脚本 `_offline/exported/
data/info/mission/jq_4z*.lua.dec` 里就是 `任务经验奖励 = 0`、`任务金钱奖励 = 0`，
是原表的数据缺口，不是难度设计。而章节门槛一路写到 36/40/45/50 级：
照抄原值的话，玩家做完整条主线到四章二回末只有 37 级，接不到 40 级的三回，
主线自 37 级起彻底断档（缺口 30 万 → 230 万经验）。

`fillMainlineExpGaps`（`questgen/emit.go`）在串链之后、写盘之前做一次跨章补平：

- 按链序把节点切成「门槛段」（连续 `level_req` 相同为一段）；
- 逐段推进 `(等级, 级内进度)`，若段末自然等级低于下一段门槛，
  把缺口均摊到**本段**节点上（余数给本段最后一个节点）；
- 只增补 `exp=0` 造成的缺口，已有非零经验原值不动；`money`/`items` 不补。

升级公式必须与服务端 `quest.go` 的 `ExpNextForLevel`（`100 + level²×100`）一致，
否则「自然等级」与玩家真实进度会对不上。

补平后（2026-12-13 实测）：

| 门槛段 | 节点 | 经验 | 段末自然等级 | 下一段门槛 |
| --- | --- | --- | --- | --- |
| 1 | 73 | 11,684 | 7 | 5 |
| 5 | 35 | 52,310 | 12 | 8 |
| 8 | 40 | 167,650 | 19 | 12 |
| 12 | 26 | 102,400 | 22 | 15 |
| 15 | 29 | 154,600 | 24 | 18 |
| 18 | 11 | 96,800 | 26 | 22 |
| 22 | 5 | 102,000 | 27 | 25 |
| 25 | 18 | 216,000 | 30 | 28 |
| 28 | 32 | 405,000 | 34 | 30 |
| 30 | 7 | 215,000 | 36 | 33 |
| 33 | 10 | 225,000 | 37 | 36 |
| 36 | 8 | 309,456（补） | 40 | 40 |
| 40 | 18 | 883,500（补） | 45 | 45 |
| 45 | 3 | 1,106,000（补） | 50 | 50 |
| 50 | 9 | 0（终章） | 50 | — |

主线合计 324 节点、4,047,400 经验，终点正好 50 级（1→50 累计需求 4,047,400）。

`TestMainlineExpCurveAudit`（`quest_curve_audit_internal_test.go`）守这条线：
顺 prev/next 走完整条链，**任何一级缺口都失败**；`TestQuestConfigRewardsMatch
ClientTable` 相应放宽为「客户端 exp>0 必须严格一致；客户端 exp=0 只允许主线补发」。


## 升级节奏（经验供给上限，2026-12-13）

经验补平解决了「主线撑不到 50 级」，但反过来的问题更严重：日常 93 条 + 活动 91 条
全部 `level_req=1`、全部「每天 1 次」，原来每条补「当前级升级需求的 10%」，
斩妖又固定给 10000 —— 1 级玩家交一次斩妖就从 1 级跳到 4 级（1→4 只要 1700），
一天把日常刷满能拿 9 级以上。等级曲线在这种情况下没有意义。

现在三条供给加上限：

| 来源 | 单次经验 | 每日上限 | 满额折算 |
| --- | --- | --- | --- |
| 日常 / 活动 | 当前级升级需求的 **5%**（`dailyQuestBonusExp`） | 日常+活动合计 **10 条**（`dailyQuestKindCap`，共用一份预算） | ≈ 0.5 级/天 |
| 斩妖 | 当前级升级需求的 **10%**（`zhanmoExpFor`，不再固定 10000） | **6 次**（`zhanmoDailyCap`，读 `ActivityDailyUsed(38)`） | ≈ 0.6 级/天 |
| 主线 | 客户端原值 + 缺口补平 | 一次性 324 节点 | 1→50 全程 4,047,400 经验 |

日常+斩妖满打满算 ≈ 1.1 级/天，且按当前等级同比缩放，到 50 级仍是这个比例，
不会出现「低等级一次跳几级、高等级一天升不了」。主线仍是主要升级路径。

上限判定落在 `dailyLimitReachedAt` 和斩妖接取处：
`IsQuestUnlocked` / `questsOnNPC` 都会走这条路径，所以做满之后任务使者菜单里
**直接不再显示**，不会出现「菜单里有、点了说已用完」。

守门测试：`TestDailyQuestKindCapBlocksExtraDailies`、`TestDailyBonusExpIsOneTwentiethOfLevel`、
`TestZhanmoExpScalesWithLevel`、`TestZhanmoDailyCapBlocksAccept`、
`TestQuestAcceptFinishAndLevelUp`（1 级斩妖只给 20、不升级）。


## 主线战斗改为「刷怪实体 + 点击开战」（2026-12-14）

用户口径：主线战斗不能是「暗雷」（接完任务 1.5 秒自动进战斗、屏上看不见怪），
必须在场景里刷出怪物 NPC，玩家走过去点它才开战。

**生成侧**（`questgen/steps.go` / `emit.go`）：

- `SynthesizeSteps` 的 fight 分支填 `scene = giver.Scene`；
- `ensureFightSpots` 再补齐 x/y：取该场景一个 NPC 的坐标，按序号往右下错开
  （`+16/+10 + 7 格步长`），场景里没有带坐标 NPC 时回落到西岐广场 (520,300)，
  人工节点（`quest_config.json`）也走同一套补点。
- 结果：主线 103 个 fight 步骤**全部**带 scene/x/y（改前只有 5 个）。

**运行侧**（新文件 `quest_fight_npc.go`）：

- 当前主线 step 是 fight 且玩家在 `step.scene` 时，在 (x,y) 附近刷出
  `enemy_count − 已完成场次` 个怪物实体（id 段 320000+，与承唐 299980/299990、
  护送 300000、序章 310000 不冲突），每个登记「动手 / 离开」菜单；
- 点「动手」（菜单 action `quest_fight`）→ `startQuestFight`，一场只打一只；
- 胜利后 `QuestOnFightWin` 计数 +1：未打满**不再自动续战**，只把剩下的怪重刷出来；
  打满则推进到下一步并清掉实体；
- 刷怪时机：进场景 / 战斗回场 / 重登（`pushSceneNPCs`）、场景切换（
  `QuestOnSceneEnter`）、追踪刷新（`refreshQuestTrack`）、上一场胜利后。
- 兼容：fight 步骤没有 scene/x/y 的旧配置仍走原来的自动开战，不会卡死。
- 坐标避让（2026-12-14 补）：生成期补点/人工节点坐标可能正好借到场景 NPC 的格子
  （如 `jq_newM031` 梦魇妖物落在周公旦 1002 场景 400,229，怪贴在 NPC 身上点不到）。
  运行期 `questFightSpawnSpot` 以基准点为圆心环形向外搜索，避开静态 NPC（2 格内）、
  玩家（1 格内）和本批已占位格，最多扩 6 圈，全占满才退回网格错开兜底。

## 交任务不再弹「选择奖励」面板（2026-12-14）

用户口径：任务一般只有一种奖励，直接发放即可，完成任务还要选奖励是多余步骤。

- 客户端 477（`task_finish_panel`）的完成按钮要求先点中一个物品/装备图标
  （`_cur_select_reward` 非空）才放行；纯经验/金钱任务没有可点图标，点「完成」
  只会被「请选择一样奖励」卡住。
- 本服奖励模型（`QuestReward`：exp/money/items 一次性发放）没有「任选其一」语义，
  `FinishQuest` 不再发 477，改为交任务后用对话小窗回一条奖励小结（
  `questRewardSummary`：经验/金钱/物品）；468 完成通知 + 469 删任务照旧。
- `BuildRewardPanel` 构造器保留（协议测试在用），不再有调用点。

## 序章后主线衔接只认主线链头（2026-12-16）

用户反馈：序章后接到的第一个任务「找到云齐正复命」交完就没有任务也没有引导了。

- 根因：`QuestAutoAcceptAfterNewbie` 只按 `prev==""` 找链头，没限定 `kind=mainline`。
  分片合并顺序里 `event.json` 排在 `main_ch*.json` 之前，而活动/支线/日常/引导任务
  大多 `prev==""`，序章结束时（10 级）活动任务 `hd_qm2013M013`【不朽的老树根】
  （找常青→前往云齐正所在之地→向云齐正复命，`next=""`）被当成链头自动接下；
  交完 `next` 为空，主线链头再也没接上，任务栏就空了。
- 修复：`QuestAutoAcceptAfterNewbie` 只考虑 `kind=mainline`（兼容旧配置/测试数据
  的 `kind==""`，统一收口到 `isMainlineQuestKind`，`AcceptQuest` 同口径），
  现在接的是主线唯一链头 `jq_fs1nbM001`【主线】前世之因。
- 老存档兜底：登录恢复（`login.go`）走默认分支时，若序章已完成（`NewbieStage>=18`）
  且没有任何进行中任务，先调 `QuestAutoAcceptAfterNewbie` 把主线链头接回来，
  再退回 `autoAcceptNextQuest`，不再落到占位 stub「初入封神」。
- 门槛断链兜底：主线下一环存在但等级/境界不够时，`FinishQuest` 用 `tipQuest`
  明确提示差什么（如「下一环【…】需要等级30级后自动接取」）；交任务发奖或升级
  （`GrantExp`）跨过门槛后自动接回主线下一环（`autoAcceptNextQuest`），不再静默断链。
- 测试：`quest_prologue_internal_test.go` 新增 `TestAfterNewbiePicksMainlineHeadNotEventHead`、
  `TestAfterNewbieNeverAcceptsNonMainline`、`TestAfterNewbieRealConfigAcceptsMainlineHead`；
  `quest_chain_continuity_internal_test.go` 新增 `TestFinishQuestGuidesWhenNextGateLocked`、
  `TestLevelUpAutoAcceptsGatedNextMainline`。
