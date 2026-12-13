# 任务系统 P3：内容补齐与脚本化（计划 + 执行记录）

日期：2026-12-13　对应设计文档：`docs/superpowers/specs/2026-12-13-quest-system-full-design.md`

## 起手问题

P2 交付后仍有 165 条「有 id、没内容」的任务：`zj_*` 传记 76 条（名字/类别/背景/描述全空）、
`xuzhang1_jq*` 32、`newbie_jq*` 17、`sj_dh2*` 12、`sj_llt2*` 7 等。
这些 id 在客户端任务面板里是空白条目，玩家能接到但看不懂在做什么。

权威文本不在 `tasks.json`，在 `data/info/mission/*.lua.dec` 的 `const_task_table`
（270 个文件，按前缀 hd74/cg46/zhixian43/jq32/fb21/sj13/zj8/zm6/tz6/sb5/ylc4/xys1）。

## P3-1 任务脚本文本补齐（本次完成）

| # | 内容 | 落点 |
|---|---|---|
| 1 | 解析 `const_task_table`：类别 / 名字 / 背景 / 描述 / 经验 / 金钱 / 物品 | `questgen/luatask.go`（`ParseLuaTasks`、`ParseLuaTaskDir`、`CleanLuaText`、`TaskText`） |
| 2 | 与客户端表合并：只补空、不覆盖、无名字不新增 | `MergeLuaTasks` + `cmd/questgen -mission` |
| 3 | 传记 / 挑战追认为 `side`，用脚本描述合成步骤 | `sideKindOf`、`ExtractSideNodes` 改用 `TaskText` |
| 4 | 扩展「别的系统接管」名单 | `OwnedByOtherSystem`：`xuzhang*`、`tz_dgtm*`、`tz_sjz*` |
| 5 | 修两个步骤合成缺陷（同时影响主线） | `steps.go`：`collectWords` 收窄；`matchNPC` 先本场景后跨场景 |

结果：`mission=1697 条脚本任务（新增 0，补全 785）`；分片
主线 324 / 支线 182（92 支线 + 76 传记 + 14 挑战）/ 日常 70 / 引导 43 / 活动 91。

### 两个步骤合成缺陷（为什么要改）

1. `collectWords` 原本含「找」，把「找岐老打听」判成收集，逼玩家去交 `RW01`。
   收窄为 `采|收集|拾取|带回|找回|寻获` 后，`zj_bajunM002` 从
   「talk 伯适 → collect RW01」变成「talk 伯适 → talk 粮草官」。
2. `matchNPC` 原先把整段文案只在本场景 NPC 池里扫，找不到就降级成任务使者。
   「找仲突」这类跨场景 NPC 因此绑不上；改为先本场景、再跨场景回落，
   命中后按 giver/target 场景差自动插 `travel`。

### 两个口径要记住

- **补空不覆盖**：脚本只填 `Name/Category/Background/Desc/Exp/Money/Items` 里为空的字段；
  人工调过的 51 条基础配置与客户端已有文案优先。
- **跨场景绑定会改主线**：`main_ch1..4` 重生成后出现 giver 换人 + 新增 `travel`
  （例：某四章节点从「绝龙岭商人 + collect RW01」变成「古殇阳(1011) + travel→绝龙岭商人(1009)」）。
  这是把文案里点名的 NPC 真正绑上，属于修好；但每次动 `steps.go` 都必须重跑主线链回放。

## 回归口径

```powershell
go test ./questgen
go test ./ -run "TestMainQuestChainPlayable|TestMainline|TestSide|TestDaily|TestGuide|TestEvent"
go run ./cmd/questgen -stats   # 期望 324/182/70/43/91
```

## 下一批（P3-2 起）

1. `sj_*` 杀劫副本任务补齐：`shajie_quest_data.json` 现 9 副本，客户端 193 条，
   缺二周目（`sj_dh2*`、`sj_llt2*` 等）；需要在 `shajie_flow_data` 里补副本轮次。
2. 25 条玩法日常（`info_routine_task` 15 + `info_timing_task` 10）依赖农场/游乐场/
   猜成语/地宫等玩法本身，等玩法落地再接。
3. 活动面板（847/897/882）次数展示目前只有任务类会写，需要把 `ActivityDailyUsed`
   接到面板字段。
