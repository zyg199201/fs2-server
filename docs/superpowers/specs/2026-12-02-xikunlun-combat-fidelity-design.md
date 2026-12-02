# 西昆仑技能实战保真修复 —— 设计文档

- 日期：2026-12-02
- 分支：`feature/go-content-chain`
- 状态：**待用户批准**
- 依据：`tmp/xk_team/01_reality_vs_desc.md`（实测取证）、`tmp/xk_team/02_code_gap.md`（代码审计）、`tmp/xk_team/03_range_142_143.md`（范围）、`tmp/zm_assertions.md`（des 断言）、`docs/重明技能修复方案.md`

## 1. 目标

让西昆仑技能在真机战斗中的实际表现与客户端 `desc` 描述一致，覆盖三类偏差：数值（公式/目标/治疗）、机制（蓄力、风怒、全队 CD）、表现（施法动画挂错单位、点选目标不命中）。

## 2. 基准与硬规则（用户拍板）

1. **`desc` 为唯一功能基准**；客户端权威表 `info_skill_config.lua.dec` 是回合数/CD/消耗/蓄力字段的权威数据源。
2. **AOE 首选目标硬规则**：所有群体伤害技能以玩家点选目标为**首选单位**，其余目标按技能描述选择 `count-1` 个。适用于全门派，非西昆仑专属。
3. **蓄力规则**：蓄力技能在本回合所有人动作完成后，按"本回合释放蓄力技能的角色速度顺序"依次释放；蓄力期间角色保持蓄力状态动画（`xuli` 状态特效），直到打出蓄力技能为止。
4. **挽歌是蓄力技能**；所有蓄力技能 `xuli` 统一改为 `1`。
5. **星落 30% 转化口径 A**：持续伤害跳伤也计入转化总量，在该 DOT 最后一跳时结算 30% 治疗。
6. 允许重新编译 `fs2_server.exe` 并重启服务端做真机验证。

## 3. 已确认缺口（证据见三份报告）

| 块 | 问题 | 证据 |
|---|---|---|
| A | 敌方 AOE 未启用"点选目标优先"（`include_selected` 全表仅水明决 132010 配置） | `fighttargets.go:463-486` |
| B | Go 侧无蓄力机制：`hold` 被当成"待机"；Python 基线有完整实现 | `fighthandler.go:84-90` vs `stub_login.py:6179-6350` |
| C | 星落 heal 目标无 `count` → 治疗全部己方；heal 目标被塞进 `3` 受击列表 → 动画挂自己身上 | `skills_data.json:42079-42088`、`fighteffect.go:1021-1030`、`fighttargets.go:536` |
| D | 星落 30% 只算即时伤害，持续伤害未转化 | `fighteffect.go:500` vs `fightturn.go:511-692` |
| E | 西风烈爆炸未波及周围单位（20:56 样本） | `tmp/xk_team/fs_2056.txt:427-437` |
| F | DOT 每跳 327→654 翻倍、风魂提前传染、无源挂 fenghun | `fs_2056.txt:384-413`、`fs_2058.txt:505-535` |
| G | 风怒 141070 无数据/无被动钩子/无玩家触发登记/状态属性不进公式 | `fighthandler.go:296-301`、`fighteffect.go:1883-1946`、`fightflow.go:616-624` |
| H | `iQiangfeng` 存档无键、`Normalize` 不回填，公式恒 0 | `state.go:196-277`、`players/100004.msgpack` |
| I | 142/143 点状缺陷（143070 公式越界阻断、142 回合数、143090 等级公式） | `tmp/xk_team/03_range_142_143.md` |

## 4. 方案

### 块 A：AOE 点选目标优先（引擎层默认）

- `fighttargets.go`：`parseTargetSpec` 后统一归一化——当 `Side=="enemy" && Selector=="sort" && Count>0` 时强制 `IncludeSelected=true`；`area` 已以点选为中心，`all` 全选无需处理。
- `sort` 分支补 `Count-1` 的截断逻辑改为"点选目标已占 1 席，其余按 `by/order` 补 `Count-1`"。
- 影响面：全门派所有敌方群体技能，必须跑全量回归（`go test ./...` + 现有技能守卫测试）。

### 块 B：蓄力机制移植（Go）

数据：
- `skills_data.json` 的 `by_group`/`by_id` 增加 `"xuli"` 字段（从客户端权威表导出）；所有 `xuli != 0` 的技能统一写 `1`；**挽歌 141080 写入 `xuli: 1`**。

引擎（对照 `stub_login.py:6179-6350` 1:1 移植）：
1. `holdHandler` 拆分：`hold` 不再等于待机；待机保留给 `auto`/`defense`。蓄力技能的施放入口仍走 `skill` 指令（客户端发 `325` 技能指令）。
2. 施放判定：`xuli == 1` 的主动技能 → 产出「蓄力姿势组」（`7,skill / 1 / 50,self,xuli,999 / 2 / 8`，不带 `13`），并把「释放组」（13 + 效果行 + `51,self,xuli`）缓存到 `BattleState.PendingCharges[opID]`。
3. 回合结算：`settleTurn` 收集完本回合全部指令后，按「非蓄力单位速度降序 → 蓄力单位速度降序」的顺序执行；蓄力单位在正常阶段完全不动。
4. 释放前校验：目标已阵亡则剥掉 `13/12/4/5/15/50,die` 相关行，整组打空则连 `13/12` 一起不发，但保留 `51,self,xuli`。
5. `xuli` 状态 bout 固定 `999`（避免 `20` 关桶递减导致特效提前消失），释放时 `51` 清除。
6. 客户端契约：蓄力特效来自 `xuli` 状态本身（`fighter.update_addon_effect`），不能带 `13`。

### 块 C：星落三处

1. `skills_data.json:42079-42088` heal 的 `target` 增加 `"count": 1`（只治血量最少 1 个单位）。
2. Composer/Composer 受击列表：`3` 只允许出现"伤害目标"，治疗目标不得进入 `3`（修复"星落动画挂自己身上"）。
3. 点选目标首选由块 A 自动解决。

### 块 D：星落 30% 转化（口径 A）

- `LingerTick` 增加 `Owner int32` 与 `DealtTotal int64`；`applyDotState` 登记时写入施法者/0；`tickLingers` 每跳把实际伤害累加到 `DealtTotal`；该 DOT 到期最后一跳（`expired` 分支）执行一次 `heal ratio=0.3`，治疗目标仍按 heal 段配置（血量最少 1 个）。
- 已确认：`instant` 首跳进入 `DealtTotal` 后，总量 = 即时 1 跳 + 后续 `turns-1` 跳。

### 块 E：西风烈爆炸

- 先复现定位：`applyExplode`（`fighteffect.go:415-446`）在 20:56 样本中未产生周围伤害。候选原因：`resolveTargets(area, around)` 返回空/仅中心；`e.env.LastValue` 未就位；`bonus.explode` 解析为空。
- 修复目标：目标有星落时，对目标周围 3×3 内其他敌方单位各造成与主伤害相同的伤害，随后清除星落。

### 块 F：DOT 翻倍 / 提前传染 / 无源 fenghun

- 现状：当前源码 `tickLingers` 无任何 327→654 的路径，传染明确"到期才触发"；与 20:53 新二进制实战不一致。
- 步骤：加临时日志（`lt.Key/Layers/Mult/__base/Rounds`、`expired` 集合、传染登记点）→ 重编译 → 打一场复现 → 定位后移除日志。
- 预期修复：DOT 跳伤恒 327（iQiangfeng=0 时）；传染仅在该状态回合数归零时触发，新状态回合数按 des 未定义 → 取 6（与 141030 turns 一致）并在 `why_impl` 注记。

### 块 G：风怒 141070

1. 数据：`skills_data.json` 新增 `by_group.141070`：`trigger(on:"cast", when_cast:"141050")` → 给施法者挂 `风怒` 状态（`attr:"iQiangfeng"`, value = 500/1000/1500/2000 按 grade × 层数, turns 5, max_layers 3, 刷新回合）。
2. 玩家触发登记：`fightflow.go:StartFight` 对玩家调用触发登记（复用 `registerSummonTriggers` 逻辑或新增 `registerPlayerTriggers`）。
3. 属性生效点：`BattleState.Attr/Attrs` 叠加 `ctx.StatesOf(fid)` 的 `activeState.Attrs`，让风怒的强风增量进入公式 scope。
4. 前置：块 H 的 `iQiangfeng` 键必须存在。

### 块 H：iQiangfeng

- `state.go:Normalize()` 补键兜底（`iQiangfeng` 及 `iQiangdi/iQiangshui/iQianghuo`），基础值按代码内测试 fixture 口径 **982**（用户未反对推荐值；实施时在配置/常量中集中定义，便于后续调整）。
- 验收：风寒 3 级伤害从 327 变 654；`15,iQiangfeng,982` 出现在战斗属性下发。

### 块 I：142/143 最小集

- 143070 落星 `dot.formula` 索引越界（补公式或改索引，加越界守卫测试）。
- 142010/142040/142080 的 `turns` 对齐客户端 `bout_last`；142080 补"N 级冰封术"等级公式；143090 按"等级+1 级百步穿杨"取值。
- 142050 声声慢口径按客户端 `bout_last=4`。

## 5. 数据变更清单

- `fs2_server/embed/data/skills_data.json`：
  - 新增 `xuli` 字段（全部蓄力技 = 1，含挽歌 141080）
  - `141020.heal.target.count = 1`
  - 新增 `by_group.141070` 与 `1410701-04.effect_defs`
  - 142/143 最小集字段修正
- `fs2_server/state.go`：`Normalize` 补 `iQiangfeng` 等键（默认 982）
- `fs2_server/fighttargets.go`：AOE 点选优先默认化
- `fs2_server/fighthandler.go` / `fightturn.go` / `fightcomposer.go` / `fightplan.go`：蓄力机制 + 治疗目标不进受击列表 + DealtTotal 账本
- `fs2_server/fightaction*.go`：风怒触发/属性叠加（按实际文件落点）

## 6. 验收

1. `go vet ./...` + `go test ./...` 全绿；新增守卫测试：
   - `TestAoEFirstTargetSelected`（点选目标必在首位/必中）
   - `TestChargeSkillPoseAndRelease`（姿势组无 13、回合末释放、51 清除）
   - `TestStarHealSingleLowestTarget`（只治 1 个血量最少单位、不进 3 列表）
   - `TestStarHealIncludesDotDealt`（持续伤害计入 30%）
   - `TestXuliFieldAllOne`（所有蓄力技 xuli=1）
   - `TestSkillFormulaIndexInBounds`（143070 越界守卫）
2. 重编译并重启 → 真机各打一场：风寒/星落（目标首选 + 动画在敌方 + 治疗 1 单位）、西风烈（爆炸波及）、挽歌（蓄力姿势 → 回合末释放 → 三态刷新/层数+1）、风怒（西风烈后强风上升）。
3. 用新录像逐条核对 `3/4/50/51/42` 命令与 desc。

## 7. 风险与回滚

- AOE 首选默认化影响全门派：以现有 42 项全门派离线断言 + `go test ./...` 回归；异常则退回按技能配置 `include_selected`（只对西昆仑启用）。
- 蓄力改造触及回合引擎：改动集中在 `settleTurn` 的排序阶段与 composer 白名单；以现有 `fightturn_internal_test.go`、`fightflow_internal_test.go` 作回归基线，失败即回滚该块。
- `iQiangfeng=982` 会改变西昆仑 8 技能数值（327→654 等），属预期；若用户后续调整只改集中常量。

## 8. 不在本轮

- 142/143 全 18 组逐句深度核对（另立任务）。
- 多人联机、敌人 AI、表现层震屏等（项目既有非目标）。
