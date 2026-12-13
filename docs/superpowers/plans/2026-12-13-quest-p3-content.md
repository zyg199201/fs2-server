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

## P3-3 / P3-4 执行记录（2026-12-13，提交 fb01c28 / 096c571）

**升级推荐「修炼之路」**（原 23 条面板条目）

- 新增步骤 `daily_done`（当天完成日常条数，可限定族）、`daily_kill`（当天普通战斗胜利）、
  `daily_party_kill`（队伍≥2 人的胜利），判定全部读服务端每日计数，跨天清零。
- `state` 增 `DailyKillDate/DailyKills`、`DailyTeamKillDate/DailyTeamKills`；
  `fightflow.onFightEnd` 只在 `FightModeNone` 且胜利时计数（副本/玄关/序章/任务战不混入）。
- 模板挂在 `questgen/side.go` 的 `recommendTemplates`：每日升级（5 条日常）、
  每日修炼（3 次师门 `cg_smll`）、每日历练（20 胜）、组队成长（10 胜），统一挂卫道（1002）。
- 顺手修的真问题：`questsOnNPC` 原本硬截 5 条，而 1002 百晓生挂 10 条传闻、轩辕挂 9 条师门，
  第 6 条以后**永远看不到也接不到**。上限放宽到 `questMenuMax = 12`（协议是变长数组，无 5 条限制）。

**阵法修炼**（6 个 `cg_*zf` 族）

- 原版要多人站阵，私服没有阵型系统，按文案「万众一心」折算成**组队作战**：
  队伍≥2 人、普通战斗胜利 5 场；6 个族统一折成 `cg_zf` 一条，避免 6 条同名日常。
- 灵兽修炼（`cg_wszd`）、装备打造（`cg_zbdz`）随 `【常规任务】` 子类规则一起进日常，
  走对话步骤（对应玩法未做）。

**仍缺**：元气任务（缺「元气灌注」玩法）、小游戏 21 条（缘生游乐场抓妲己/烧狐狸、算卜）、
封神榜 18、地宫/十绝阵 7、结拜/争妍园/家园等对应系统。
