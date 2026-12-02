# 西昆仑技能实战保真修复 实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: 使用 team 方式执行（Lead 协调 + 3 队友按文件所有权并行）。步骤用复选框跟踪。

**Goal:** 让西昆仑技能真机表现与 `desc` 一致：AOE 点选目标优先、蓄力机制、星落治疗/转化/动画、西风烈爆炸、DOT 数值、风怒、iQiangfeng、142/143 最小集。

**Architecture:** 数据（`skills_data.json`）由 Lead 独占；引擎按文件所有权分两个队友（回合引擎 vs 效果/目标/属性），测试由第三个队友独立写守卫。Lead 负责构建、重启、真机验证与最终审查。

**Tech Stack:** Go（`fs2_server`，标准库 + 内嵌 JSON 数据）；客户端 `info_skill_config.lua.dec` 为蓄力/回合/CD 权威源。

**Spec:** `fs2_server/docs/superpowers/specs/2026-12-02-xikunlun-combat-fidelity-design.md`

## Global Constraints

- `desc` 为唯一功能基准；客户端权威表 `info_skill_config.lua.dec` 是 `xuli`/`bout_last`/`bout_cd` 权威数据源。
- AOE 硬规则（全门派）：点选目标为首选单位，其余按描述补 `count-1`。
- 蓄力规则：本回合所有人动作完成后，按释放蓄力技能的角色速度顺序释放；蓄力期间保持 `xuli` 状态动画；释放时 `51` 清除。
- 所有蓄力技 `xuli` 统一为 `1`（含挽歌 141080），全表 45 个蓄力技。
- 星落 30% 转化口径 A：DOT 每跳累计，最后一跳结算。
- `iQiangfeng` 基础值 **982**（集中常量定义）。
- 禁改 `Embed` 之外的运行数据源；禁改客户端资源；每次提交前 `gofmt`、`go vet ./...`、`go test ./...` 全绿。
- 现有 137 个测试文件与 `verify_*.py` 口径不得回归。

## File Ownership（写范围，硬边界）

| Owner | 文件 |
|---|---|
| Lead | `fs2_server/embed/data/skills_data.json`、构建/重启/验证 |
| engine-turn | `fs2_server/fightflow.go`、`fightturn.go`、`fightcomposer.go`、`fightplan.go`、`fightcmd.go`、`fighthandler.go` |
| effect-target | `fs2_server/fighttargets.go`、`fighteffect.go`、`state.go`、`fighttrigger.go` |
| test-guard | `fs2_server/xk_fidelity_test.go`（新建）、`tmp/xk_team/04_test_report.md`（新建） |

跨 owner 的接口（先定契约，后各自实现）：
- `BattleState.PendingCharges map[int32]*CastPlan`（engine-turn 定义，effect-target 不碰）
- `LingerTick.Owner int32`、`LingerTick.DealtTotal int64`（engine-turn 定义与累计；effect-target 只读）
- `targetSpec.IncludeSelected` 默认化在 `fighttargets.go`（effect-target），engine-turn 不碰选择器内部
- `BattleState.Attr/Attrs` 叠加状态属性（engine-turn `fightflow.go`）
- `state.Normalize()` 补 `iQiangfeng`（effect-target）

---

### Task 1（Lead）: 数据补丁

**Files:** Modify `fs2_server/embed/data/skills_data.json`

- [ ] Step 1: 从 `info_skill_config.lua.dec` 导出 `xuli` 字段，写入 `by_group`/`by_id`；45 个非 0 技能统一写 `1`；**141080 写 `1`**（当前客户端表为 0，按用户决定改）。
- [ ] Step 2: `141020.effect_defs[1].target` 加 `"count": 1`。
- [ ] Step 3: 新增 `by_group.141070`（风怒）与 `by_id.1410701-04.effect_defs`：`{"type":"trigger","params":{"on":"cast","when_cast":["西风烈"],"effects":[{"type":"buff","params":{"state":"风怒","attr":"iQiangfeng","turns":5,"max_layers":3,"value_by_grade":[500,1000,1500,2000]}}]}}`（字段名以 effect-target 确认的 buff 原语为准）。
- [ ] Step 4: 142/143 最小集：143070 `dot.formula` 越界修正；142010/142040 `turns` 对齐 `bout_last`（4/6）；143090 按等级+1 公式；142050 `turns=4`。`effects_detail` 与 `effect_defs` 同步。
- [ ] Step 5: `python -c` 校验 JSON 可解析 + 断言 xuli 计数 45、141080=1、141070 存在。

### Task 2（effect-target）: AOE 首选目标 + 爆炸 + heal + iQiangfeng

**Files:** Modify `fs2_server/fighttargets.go`、`fighteffect.go`、`state.go`、`fighttrigger.go`
**Interfaces:**
- Consumes: 数据 `include_selected`（Task 1）
- Produces: `targetSpec` 默认 `IncludeSelected` 行为；`applyExplode` 修复；`Normalize` 补键

- [ ] Step 1: `fighttargets.go` `parseTargetSpec` 归一化：`Side=="enemy" && Selector=="sort" && Count>0` → 强制 `IncludeSelected=true`；`sort` 分支截断改为“点选目标占 1 席 + 其余按 by/order 补 Count-1”。
- [ ] Step 2: 写 `TestAoEFirstTargetSelected`（点选目标必在结果首位且必中）——可放 `xk_fidelity_test.go`（test-guard 写，effect-target 只留函数），接口定：`resolveTargets(ctx, spec, caster, force, order)`。
- [ ] Step 3: `applyExplode` 定位：确认 `resolveTargets(area/around)` 与 `e.env.LastValue`；修复后周围 3×3 其他敌方各受等额伤害（20:56 样本期望 `900004/900005` 受击）。
- [ ] Step 4: `state.go Normalize()` 补 `iQiangfeng`（及其他 `iQiang*`）缺失键，默认 982；常量集中定义。
- [ ] Step 5: `fighttrigger.go` 的 trigger 收集支持玩家被动技 `by_id`（若 engine-turn 的登记入口只用 `collectSummonTriggers`，补一个 `collectPlayerTriggers` 导出）。

### Task 3（engine-turn）: 蓄力机制 + 受击列表 + DOT 累计 + 风怒接入

**Files:** Modify `fs2_server/fightflow.go`、`fightturn.go`、`fightcomposer.go`、`fightplan.go`、`fightcmd.go`、`fighthandler.go`
**Interfaces:**
- Consumes: 数据 `xuli`（Task 1）、`by_group.141070`（Task 1）
- Produces: `BattleState.PendingCharges`；`LingerTick.Owner/DealtTotal`；蓄力姿势/释放组

- [ ] Step 1: `holdHandler` 改语义：`hold` 不再等于待机（待机保留 `auto`）；蓄力技能仍走 `skill` 指令，`fighthandler` 判定 `data.XuliOf(skillID)>0` 后产出姿势计划。
- [ ] Step 2: 姿势组：`7,skill / 1 / 50,self,xuli,999 / 2 / 8`（无 13、无 12）；`BattleState.PendingCharges[opID]` 缓存释放计划（13+效果+`51,self,xuli`）。
- [ ] Step 3: `settleTurn` 排序：非蓄力单位速度降序 → 蓄力单位速度降序；蓄力单位正常阶段不执行，回合末按缓存释放。
- [ ] Step 4: 释放前校验目标阵亡剥行（`13/12/4/5/15/50,die`），整组打空则连 `13/12` 去掉但保留 `51,self,xuli`。
- [ ] Step 5: 星落受击列表：`fightcomposer` 的 `3` 只收伤害目标；治疗目标只出 `4/15`（不回填 `3`）。
- [ ] Step 6: `LingerTick` 加 `Owner`/`DealtTotal`；`tickLingers` 每跳累计实际伤害；到期最后一跳用 heal `ratio=0.3` 结算（治疗目标按 heal 段 `count:1`）——调用 `EffectEnv`/`emitHeal` 既有接口。
- [ ] Step 7: 风怒：`StartFight` 对玩家登记 trigger（`cast` 事件 + `when_cast=西风烈`）；`Attr/Attrs` 叠加 `ctx.StatesOf(fid)` 的 `activeState.Attrs`，使 `iQiangfeng` 增量进入公式 scope。
- [ ] Step 8: F 块临时日志：`tickLingers` 打印 `lt.Key/Target/Layers/Mult/Rounds/__base` 与 `expired` 集合、传染登记点；重编译复跑后定位 654/提前传染。

### Task 4（test-guard）: 守卫测试与验证

**Files:** Create `fs2_server/xk_fidelity_test.go`、`tmp/xk_team/04_test_report.md`
**Interfaces:** 读 Task 1-3 的产物

- [ ] Step 1: `TestXuliAllOne`：`skills_data.json` 中所有 `xuli!=0` 的技能 `xuli==1`；141080 的 xuli==1。
- [ ] Step 2: `TestAoEFirstTargetSelected`：构造 5 敌 + 点选最慢目标，断言结果首位=点选目标、数量=4。
- [ ] Step 3: `TestStarHealSingleLowest`：heal 目标解析只返回 1 个、且为 `hp_percent` 最低；`3` 列表不含治疗目标。
- [ ] Step 4: `TestChargeSkillPoseAndRelease`：蓄力技指令产出姿势组（含 `50,self,xuli,999`、无 13），回合末产出释放组（含 13 与 `51,self,xuli`）。
- [ ] Step 5: `TestStarHealIncludesDotDealt`：即时+持续伤害总量 30% 结算（口径 A）。
- [ ] Step 6: `TestSkillFormulaIndexInBounds`：全 `by_group` 公式索引 < `formulas` 长度（抓 143070）。
- [ ] Step 7: `TestIQiangfengNormalize`：旧存档 `Normalize` 后 `iQiangfeng=982`。
- [ ] Step 8: 实现完成后跑 `go test ./...` 并写报告 `tmp/xk_team/04_test_report.md`。

### Task 5（Lead）: 构建、重启、真机验证、最终审查

- [ ] Step 1: `gofmt -w`、`go vet ./...`、`go test ./...` 全绿。
- [ ] Step 2: 重编译 `fs2_server.exe`，重启（记录启动时间/日志），确认客户端可重连。
- [ ] Step 3: 真机各打一场：风寒/星落（点选必中、动画在敌、治疗 1 单位）、西风烈（爆炸）、挽歌（蓄力→释放→刷新/叠层）、风怒（强风上升）。
- [ ] Step 4: 新录像逐条核对 `3/4/50/51/42`，更新 team 报告。
- [ ] Step 5: 最终 diff 审查 + 提交（一次或按块多次）。

## Review Focus

- AOE 默认首选会不会改变其他门派既有技能的目标数/顺序（回归 137 测试）。
- 蓄力与 `19/20` 关桶、324 门控的交互是否导致跳回合/特效残留。
- 星落 heal 目标既进 `4` 又进 `3` 的客户端表现（禁止）。
- `xuli=999` 在回合结束 `20` 递减下的存活（客户端 `bout_end` 只减非 999）。
- `iQiangfeng=982` 后西昆仑 8 技能数值全变，需录像确认无溢出（`skillMaxDamage` 钳制）。
