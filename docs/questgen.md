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



