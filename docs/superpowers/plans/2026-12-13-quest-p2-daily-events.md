# 任务系统 P2（日常循环 + 活动 + 新手引导）实施记录

日期：2026-12-13
分支：`feature/go-content-chain`
前置：P0 修硬伤、P1 主线 324 节点全通、支线 92 节点（`9916b42`）已完成。

## 这一批做了什么（4 个提交）

| 提交 | 内容 | 结果 |
|---|---|---|
| `33d8eab` | 日常/周常次数引擎 + 支线日常 33 条 | 多槽并行、跨天跨周重置、每日上限 |
| `dccc537` | 师门/农场/家族/常规日常 39 条 | 日常总数 72 |
| `a54be13` | 新手引导 43 条 + 传闻日常 13 条 | 引导一次性，传闻按天可做 |
| `328af06` | 节日/周末/公测庆典活动 89 条 | 周末窗口 + 10 周轮换 |

当前任务配置总量：主线 324 + 支线 92 + 日常 68 + 引导 43 + 活动 89 = **616 条**。

## 关键设计决定（都写进了代码注释与 docs/questgen.md）

1. **槽驱动**：`AcceptQuest` 不再要求「ActiveQuestID 为空」，主线、支线、日常可以并行；
   `SetMainQuest` 只维护主线镜像，其它任务只动自己的槽。
2. **日常不进 `CompletedQuests`**：写进去玩家第二天就接不到；日常只在 `DailyDone` 记次数，
   跨天（本地日键）清零、跨周（ISO 周键）清零。日常链前置判定是「今天做过」。
3. **NPC 菜单排序改为「主线 > 支线 > 日常」**：菜单最多 5 条，否则 level_req=1 的日常会把
   主线挤出窗口（`TestQuestMenuPrefersMainlineOverDaily` 锁死）。
4. **日常经验补发**：客户端表里日常经验普遍是 0（真实奖励走活动面板），照抄等于白做；
   完成时按「当前等级升级所需的 1/10」补发（`dailyQuestBonusExp`），不写死绝对值。
5. **活动窗口（本项目自定）**：`weekend` = 周六日；`rotate` = ISO 周号 % cycle == slot，
   每周开 3 组，10 周一轮。原版靠真实节日，私服照抄等于把 89 条永久锁死。
6. **生成器不碰别的系统的任务**：`OwnedByOtherSystem` 跳过 `cg_hs*`（护送由
   `escort_config.go` + 万兽护送流程负责，改写会让 473 面板丢奖励文案）。

## 踩到的坑（都已复现并修掉）

- **同族同名档位被当成链**：`cg_mrsjM001–M009` 全叫「[随机]大侠风范」、奖励 32/64/96 万，
  是等级档不是九环。按「族 + 名字」折叠成一条 + `equiv`，日常一律不串链。
- **奖励对齐测试反咬**：折叠时若取「最大经验」，`TestQuestConfigRewardsMatchClientTable`
  会按 id 报 exp 不符 → 折首条、保留其原奖励。
- **`slot: 0` 被 `omitempty` 吞掉**：服务端默认值就是 0，功能正确，但统计脚本按字段
  分组时会出现空组，排查时别慌。
- **测试污染全局任务单例**：`setupQuestTest` 注入「两条任务」的内存配置且不清理，
  后续按 id 遍历全表的完整性测试会看到 0 条支线。修法两条：`setupQuestTest` 加
  `t.Cleanup(resetQuestConfigForTest)`；完整性测试统一用 `mustLoadRealQuestConfig(t)`
  强制重载真实嵌入配置。

## 回归口径

```powershell
go test ./questgen -count=1
go test ./ -run "TestQuest|TestDaily|TestSide|TestGuide|TestEvent|TestMainline|TestMainQuest" -count=1
go test ./ -count=1   # 整包约 240 秒
```

整包已知的**改动前既有**失败（与本批无关）：`TestBuildShowQuestPanelWireFormat`、
`TestShajieTempExitNPC_NoTeamReloginExit`；工作区里他人的装备/门派改动会带来
`TestLegacyStrengthenMaterialByPrior` 之类波动，不要算在任务系统头上。

## 还没做的（下一批）

- `info_routine_task`/`info_timing_task` 的 25 条玩法日常：完成路径依赖农场、游乐场、
  猜成语、地宫等未实现玩法，硬接会变成「点一下就完成」的假任务。
- 杀劫副本任务（`sj_*` 151 条，崇城 31 / 临潼关 24 / 七宝乾坤 21 …）：要等副本实例
  与结算接线。
- `【节日活动】` 里少量「祝福雅安」「船票船票」等现实事件任务：已按轮换开放，但文案
  已过时，若要重写文案需另立一批。
- 847/897/882 活动面板的「次数展示」还只有任务类会写，玩法类计数要各玩法自己接。
