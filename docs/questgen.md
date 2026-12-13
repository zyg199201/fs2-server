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

# 重新生成分片
go run ./cmd/questgen -out embed/data/quests
```

参数：

- `-tasks`：客户端任务表路径（默认 `../fs2_emu_dev/data/tasks.json`）；
- `-npcs`：服务端 NPC 表（默认 `embed/data/npcs.json`）；
- `-base`：已手调的任务配置（默认 `embed/data/quest_config.json`）。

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
  由 `questsOnNPC` 聚合（最多 5 条）。

## 回归

- `go test ./questgen`：抽取 / 步骤合成 / 章回配置 / 分片生成；
- `go test ./ -run TestMainQuestChainPlayable`：把 324 节从头到尾真跑一遍接/交；
- `go test ./ -run TestMainline`：链结构（链头唯一、prev/next 双向、步骤可执行、
  等级曲线铺开）。

改客户端表或改生成规则后，必须重跑「生成 + 上面三条」，并确认节点数仍是 324
（变了就说明去重口径被破坏，先查 `ExtractNodes` 的 `betterBase`）。
