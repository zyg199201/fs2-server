# 战斗指令引擎重构设计（基于客户端契约审计）

- 日期：2026-12-01
- 状态：已批准（执行计划：docs/superpowers/plans/2026-12-01-fight-cmd-redesign-plan.md）
- 依据：客户端反编译源码 `_offline/exported/game/fight/**`（唯一事实来源）+《战斗流程发包顺序手册 v2》（已对照源码审核通过）

## 1. 背景

真机症状：①不管点什么操作都表现为"释放技能"；②敌方只有一只怪有动作；③回合制基本逻辑（角标、防御、逃跑、死亡）缺失。

根因（代码定位）：

| 症状 | 根因 | 位置 |
|---|---|---|
| 选什么都放技能 | 325 解析按 i32 数组瞎扫 7 位数字当技能 id，完全没解析命令类型；所有指令一律组"施法"流 | `fightflow.go HandleFightCmd / pickSkillID` |
| 敌方只有一人动作 | enemyTurn 用一个 builder（casterID 固定 900001）把所有怪的攻击合并成一次施法 | `fightflow.go enemyTurn` |
| 回合制逻辑缺失 | 无 `6,fid` 熄角标、无 `17` 收尾、无防御/逃跑分支、玩家死亡无处理 | `fightflow.go` |

## 2. 客户端契约（审计结论，全部经源码验证）

### 2.1 上行 325（rpc_server_fight_cmd）

`[i32 op_id][u32-len str cmd][str skill_id][str force][str order]`，字符串 UTF-8。
cmd ∈ {attack, skill, defense, item, auto, escape, hold, summon, fabao, catch}（客户端 fight_const CMD_*）。
- 普攻：cmd="attack"、skill_id="attack"、目标 force/order（fight_info.lua.dec:1035）
- **直接点敌方单位**：cmd="skill"、skill_id="1000000"（`FIGHT_CONST.SKILL_ATTACK`）、目标 force/order
  （fight_select_mgr.lua.dec:1682-1693 → 1748-1750 → 1547）。不是 attack——
  只有「攻击」按钮与自动战斗才发 attack；不识别 1000000 会让点敌人退化成待机
- 防御：cmd="defense"、skill_id="defense"、0,0（fight_operate_mgr.lua.dec:79）
- 技能：cmd="skill"、skill_id、目标 force/order

### 2.2 下行命令（fight_protocol.lua.dec + FIGHT_CMD_ID 表）

- 321 帧内 `;` 分隔命令、`,` 分隔字段；数字 id 1-99 映射中文命令名
- 动作级命令（3/4/5/13/14/15/50/51/52/82/83 等）仅在 `7…1…2…8` 的 cur_action 窗口内生效（P10）
- 11/12 挂 cur_skill_info（7→8 级）；13 每动作组第一条生效
- 组内消费顺序由 do_action_modules 决定：粒子→4/5→受击动画(3)→46/47→15→50/51/52→die→82（P11）。**注：P11 指客户端分桶播放顺序（解析阶段按命令名归桶，桶间按 steps 固定序），组内 wire 顺序无约束**（手册 §8.4：字段顺序不影响播放顺序）
- 血条/蓝条只认 `15 属性 iHpPercent/iMpPercent`；46/47 写小写 hp_percent 无人监听（死通道）
- 16 点亮 force==1 全体角标；17 熄灭全体；6 按单位熄灭 → **每单位选完指令必须发 6,fid**
- 20 回合结束：客户端把所有技能/物品 CD 各减 1，且开新命令桶 → **每回合只发一次，置于全部动作之后**
- 死亡三条件同组满足：目标∈3受击 + 累计负伤害 + `50,…,die`；`82` 与 `50,die` 同组其后（P7/P11/P8）
- 收场："战斗立即结束"（字符串原文，UTF-8）与 `61,result` 互斥，二者都会 _really_end

### 2.3 手册审计修正项

- §0 "46/47 无人监听"结论正确，机制描述补全：46/47 被 onhit 消费（排在 15 前），写 prop `hp_percent/mp_percent`，而血条监听 `iHpPercent/iMpPercent`，故等效死通道
- 77/86 都是"保护"、72/95 都是"人物朝向"（重复注册，服务端无影响）
- 66 可操作列表字段全部是 fighter_id —— 现 Go 代码 `"66,uid,6,uid"` 把 6 混进去是 bug

## 3. 设计

### 3.1 解析层（新文件 fightcmd.go）

```go
type FightCmd struct { OpID int32; Action, SkillID string; Force, Order int32 }
func parseFightCmd(payload []byte) (FightCmd, bool)
```

未知命令忽略并日志。Action 白名单即 2.1 的十个值。

### 3.2 指令分支（语义自定义，遇不确定处才参考 Python）

| cmd | 客户端表现 | 服务端逻辑 |
|---|---|---|
| attack | 单动作组，13 用 1110101（客户端表内存在的战击动画 id） | 伤害 = `Attrs["iAttack"]`（手册不规定普攻公式，属服务端自由度；Python stub 普攻实为 0 伤害，是缺陷不照抄） |
| skill | 现有 WireBuilder 公式流 | 校验 skillID∈玩家技能表（否则按防御处理）；CD 检查；扣蓝（Need 公式）+ 组内 `15 iMpPercent`；命中后发 `42,uid,skill,cd` |
| defense | 无动作组 | 置本回合免伤标志（敌方伤害减半），回合收尾清除 |
| escape | 动作组内 `83,uid`（客户端有逃跑演出） | 直接收场回城，不记斩妖 |
| hold/auto/item/summon/fabao/catch | 无动作组 | 空过一回合（M5 接入宠物/法宝/物品后再实现） |

每条玩家指令先发 `6,opID`（熄角标）。

### 3.3 回合引擎

```
18/19/16 开场（StartFight，不变）
→ 玩家 325 → 6,op → 玩家动作组（一条 7…8 消息）
→ 敌方行动：每只活怪独立一条 7…8 消息
   [7,1110103][11,eid][12,1,玩家order][1][13,eid,1110103,1,玩家order]
   [3,uid][4,uid,-dmg,""][15,uid,iHpPercent,pct][2][8]
   伤害 = 500×(0.9~1.1 浮动)，玩家防御时减半
→ 玩家死亡：在同一怪的组内追加 [50,uid,die][82,uid]（负伤害/3受击/百分比0同组已满足）
   → 失败收场
→ 敌方全灭 → 胜利收场
→ 收尾：17 → 20 → 服务端 CD 表递减 → 18(next)/19/16,60
```

### 3.4 收场

胜利/失败/逃跑统一 `FinishFight`：只发"战斗立即结束"（UTF-8），不发 61（互斥）；
回满血蓝、回原场景；仅胜利且斩妖战计数。

### 3.5 不动的东西

- `fightbuilder.WireBuilder` 保留——W1-W7 与 P10/P11 契约经审计全部成立
- StartFight 的 60/65/62/15/67/70/16 骨架保留，仅修 66 bug

## 4. 全指令适配架构（宠物技能 / 法宝技能 / 物品等）

问题：怎么保证同一套发包引擎适配全部十种操作、且未来接入宠物/法宝/物品时不重构？

答案：**三层流水线 + 统一中间表示（IR）**。十种指令的差异只在“结算”，表现与组装完全共享。

### 4.1 中间表示：CastPlan

所有指令的产出物统一为一个或多个 CastPlan（一次施法计划）：

```go
type CastPlan struct {
    CasterID int32   // 施法者 fighter_id（玩家 / 灵兽 / 法宝 / 怪物）
    SkillID  string  // 必须存在于客户端 client_skill 表
    Force    int32   // 13 放法落点 force
    Order    int32   // 13 放法落点 order
    Groups   []ActionGroup // 1..2 动作组（1 组或多组连击）
}
type ActionGroup struct {
    Hits     []int32       // 3 受击
    Rows     []EffectRow   // 4 加血/5 加法（负=伤害）
    Percents []PercentRow  // 15 属性（iHpPercent/iMpPercent/…）
    Addons   []AddonRow    // 50/51/52（addon_id 必须在 fight_status 表）
    Dies     []int32       // 50,die + 82（同组三条件由 composer 校验）
    Quits    []int32       // 82
    Escapes  []int32       // 83
}
```

### 4.2 指令适配层：handler 注册表

每条指令一个 handler，实现统一接口，只依赖 TurnCtx、只产出 CastPlan：

```go
type ActionHandler interface {
    Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error)
}
var actionHandlers = map[string]ActionHandler{
    "attack": attackHandler{}, "skill": skillHandler{},
    "defense": defenseHandler{}, "escape": escapeHandler{},
    "hold": holdHandler{}, "auto": holdHandler{},
    "item": itemHandler{}, "summon": summonHandler{},
    "fabao": skillHandler{}, "catch": catchHandler{},
}
```

新增指令/玩法 = 新增一个 handler，不碰引擎。

### 4.3 单位类型路由：一个 skillHandler 通吃角色/宠物/法宝技能

关键事实（客户端实证）：
- 法宝技：客户端发包前自己把 op_id 换成法宝 id（`fight_info.lua.dec:951-957`，`skill_type=="法宝"`）→ **服务端收到的 op 就是法宝 fighter_id**，无需区分 cmd
- 宠物技：op 是灵兽 fighter_id；宠物技 id 是 2~3 位 base+等级位（另一套表）
- 物品：`cmd="item"`、skill_id=物品 id（`fight_item_wnd.lua.dec:24` + CMD_USE_ITEM="item"）；目标交互按物品表 `fight_cmd_type` 决定

因此 skillHandler 内部按 **op 的单位类型**路由技能目录与公式源：

```go
switch ctx.UnitType(cmd.OpID) {
case UnitHero:  公式 = skills_data.json（角色 7 位 id）
case UnitSummon: 公式 = 宠物技能目录（base_id 去等级位，M5 接入）
case UnitFabao: 公式 = 法宝技能目录（M5 接入）
}
```

参战单位在 62 添加战士 / 64 添加法宝 时登记类型（UnitHero/UnitSummon/UnitFabao/UnitEnemy），
路由与敌方 AI 共用同一张单位表。

### 4.4 操作者队列：一回合多个操作者（玩家 + 灵兽）

- `66 可操作列表` = 本回合可操作单位（玩家 + 存活参战灵兽）；`70 操作面板` 按 fighter 分别下发
- 每收到 325：校验 op 在本回合列表内 → 缓存 → 发 `6,op` 熄角标
- 集齐全部操作者（或 30s 超时，超时者按 defense 兜底）才进入结算，顺序按 66 列表（玩家先、灵兽后）
- 这是手册 §7.2 的“玩家指令缓存等灵兽”机制，作为引擎通用能力实现，而非特判

### 4.5 组装层：composer 机械保证契约

- 每个 CastPlan → 一条 321 消息（7…8，内部 1…2 组）
- `20` 只在整回合全部动作（含敌方反击）之后发一次；`42/43` CD 在 20 之后
- WireBuilder + seqcheck 守卫保留：handler 写错也发不出违反 P10/P11/W1-W7 的流
- composer 是唯一出口，**handler 不允许直接拼字节**

### 4.6 资源 id 校验：防“静默劣化”

客户端对不存在的 id 一律静默跳过（无图标/无特效/显示 ?id），服务端必须防：
- 一次性导出 `client_skill.lua.dec` → `embed/data/client_skill.json`（合法技能 id + skill_effect/effect_type/skill_type）
- 一次性导出 `info_fight_status.lua.dec` → `embed/data/fight_status.json`（合法 addon_id 清单）
- **测试期断言**：所有 CastPlan.SkillID ∈ client_skill（die/xuli 等内置键除外）、AddonRow.ID ∈ fight_status
- 不达标即测试红，而不是真机上“怪不倒地/没特效”慢慢排查

### 4.7 效果完整性保障：多效果技能不漏效果

问题：一个技能常常同时带 2~3 种效果（伤害+控制、伤害+持续伤害、治疗+驱散…）。skills.json 实测 **52/111 个技能是多效果**，还有尸爆（131100）这类嵌套 `on_death` 效果。怎么保证 Go 引擎不漏？

**根基事实（配置实证）**：效果清单不是代码推断出来的，而是每条技能配置里**显式声明的 `effects` 数组**——共 20 种效果类型（damage/dot/heal/revive/dispel/debuff/purge/spend/copy_state/buff/restore_mp/refresh/shield/gain/taunt/control/interrupt/cd_up/reveal/drain）。因此“漏效果”只可能发生在两处：**类型→线路的映射不穷尽**、**结算时机遗漏**。分别用机制封死：

**① 封闭枚举 + 穷尽映射（编译/测试期防漏）**

效果类型 → 发包行的映射表是封闭的，Go 用 `switch` 且 **default 必须报错**：

```go
// 每种效果类型一个映射函数：产出 ActionGroup 行（+引擎侧登记）
func applyEffect(ctx *TurnCtx, g *ActionGroup, eff Effect, ...) error {
    switch eff.Type {
    case "damage", "drain":  g.Rows += 负数行; g.Percents += iHpPercent
    case "heal":             g.Rows += 正数行; g.Percents += iHpPercent
    case "dot":              g.Addons += 状态表id; ctx.Lingers += LingerTick{...}   // 见③
    case "buff", "debuff":   g.Addons += 50/52; g.Percents += 15
    case "control", "taunt", "interrupt": g.Addons += 状态id; ctx.Flags += 控制标记   // 见③
    case "dispel", "purge":  g.Addons += 51
    case "revive", "shield", "spend", "gain", "restore_mp", "refresh",
         "cd_up", "reveal", "copy_state": ...各自模板...
    default:
        return fmt.Errorf("未知效果类型 %q（技能 %s）——禁止静默跳过", eff.Type, skillID)
    }
}
```

配套测试：**遍历 skills.json 全部技能，收集实际出现的效果类型集合，逐个断言映射表覆盖**——配置里冒出新类型而映射缺失时，测试直接红，而不是真机上“怎么少了个效果”慢慢排查。

**② Manifest 覆盖校验（逐技能语义断言）**

对每个多效果技能，测试断言“声明的每种效果都在产出的 CastPlan 行里有对应物”：

```go
// 对 skills.json 每条技能渲染 CastPlan，然后：
for eff := range skill.Effects:
    assert planCovers(plan, eff)   // damage→有负4行；dot→有50行+Linger登记；
                                   // control→有50行+控制标记；heal→有正4行…
```

composer 不丢行（W1-W7 结构守卫只管顺序不管语义），语义完整性由这条 manifest 测试兜底——handler 忘写效果 = 测试红。

**③ 持续伤害（dot）与控制（control）的结算时机——引擎级登记，不靠 handler 记性**

这两类效果的危险点是“当场发了包、之后没人管”：

- **dot（持续伤害）**：施法回合只发 `50 状态,目标,dot_id,回合数`；每回合的跳伤由引擎在**回合头**统一结算——`LingerRegistry`（技能施放时登记 `目标/公式/剩余回合`），每轮生成 tick CastPlan 走同一个 composer 发 `4 负值 + 15 血条`，回合数用尽自动发 `51 清除`。**漏跳伤 = 回合头没查 Linger 表，属引擎主循环代码，单测锁定**（打一回合中毒 → 断言下回合开头有 tick 包）。
- **控制（control/taunt/interrupt）**：发 `50 状态` 之外，还必须在 `UnitState.Flags` 登记“本回合不可操作/被迫攻击某目标”——**下一回合的 66 可操作列表生成时读取 Flags**（被控单位不在列表里），控制自然持续到 `51` 清除。漏控制 = 列表生成没查 Flags，同样单测锁定。
- **嵌套效果（on_death / 触发型）**：产出“延迟 CastPlan”进触发队列（如尸爆：目标死亡 → 回合尾触发 AOE），触发时仍走 applyEffect 递归，**同一套穷尽 switch 与 manifest 校验递归生效**。

**④ M5（362 个导出技能）的兜底：跨语言 golden 对照**

②③ 校验的前提是 `effects` 数组本身完整。对 M5 从 desc 公式导出的技能，配置漏声明是测不出来的——用方案 A 既定的 golden 对照兜底：同一输入喂 Python 引擎与 Go 引擎，逐技能比对伤害序列/命令流字节，Python 侧多发出的效果行即 Go 侧漏项。

**总结**：不漏效果靠四道闸——穷尽 switch（防映射缺失）→ manifest 逐技能断言（防 handler 漏写）→ Linger/Flags 引擎登记（防时机遗漏）→ golden 对照（防配置漏声明）。每一道都是测试红，不是真机黑盒排查。

### 4.8 战斗录像（.fsrep）黄金语料与调试闭环（用户确认暂无官方样本）

**客户端实证**（fight_info.lua.dec:1500-1518、fight_replay.lua.dec）：
- 客户端开 `fightreplay=1` 配置后，把收到的每条 S2C 战斗消息**原样拼接**（add_replay_msg），存为 `replay/<角色名>/战斗录像<id>-<时间>.fsrep`，"leonink" 密钥加密
- 文件格式：`FSRE;coding,<gbk|utf8>;录像信息,服务器,...;录像信息,人物ID,...;` + 分号分隔的原始命令流（每条 msg 与 321 下行流同构）
- **回放无独立解码器**：按"；"切分 → 按“回合结束”分桶 → 跳转回合时用状态合并表（msg_combine_config：15 属性/50 增状态/51 清状态/62 添战士/死亡离场/逃跑 为“可重建状态”）→ 逐条喂回 rpc_client_fight_msg——与 321 解析同一套代码

**设计决策**：
1. **与 4.7-B 共用解码器**：Go 测试侧移植的 fight_protocol 解析器（~200 行）同时用于 ① 编码回环自检（我方输出 → 解码 → 与 CastPlan 意图比对）② .fsrep 解析（解密 → 切分 → 分桶）——一份代码两用
2. **语料定位：自有积累**（暂无官方样本）：真机联调期开启 fightreplay，用 Go 服务器打的每场战斗都产 .fsrep；出现“真机表现不对”时直接解析复盘，不复现现场。日后拿到官方服务器样本（若可达）即升级为权威行为基准
3. **结构 diff 工具**（实现期交付）：`fsreplay` 小工具——解析 .fsrep → 按回合分桶 → 输出逐回合消息序列摘要（消息类型+参数骨架，数值类参数可脱敏）；用于人工审查与后续自动化 diff
4. **消息分类佐证**：msg_no_replay 名单（10 技能准备/66 准备完毕/67 技能列表/70 操作面板/42 技能CD/等待指令开始/结束等交互控制类不进录像）印证"交互控制类 vs 演出类"分层，与本设计 §3 的消息分层一致——录像侧不记录交互控制消息，正好简化语料 diff 的噪声。（勘误：原文"43 技能CD"系笔误，43 是物品CD，技能CD 是 42——fight_protocol.lua.dec:225-241 实证）

## 5. 验收

- 单测：325 解析（含畸形包）；attack/skill/defense/escape 分支；敌方逐怪独立消息；玩家死亡收场；CD/耗蓝；操作者队列（玩家+灵兽两条 325 才结算、超时兜底）；CastPlan→wire 的契约断言（SkillID/addon_id 白名单）；**效果完整性四道闸**（穷尽 switch 无 default 漏项、manifest 逐技能覆盖断言、dot 下一回合 tick 包存在、控制单位下一回合 66 列表不含它）；**解码回环**（fight_protocol 移植解码器：我方输出解码结果 == CastPlan 意图）
- 工具：`fsreplay` 能解析 .fsrep（leonink 解密 → 分号切分 → 回合分桶 → 摘要输出），用真机联调产生的自有录像验证
- 真机：普攻打怪有挥砍动画、指定目标倒地消失；五只怪轮流出手；防御减伤；逃跑能退场；技能有 CD/耗蓝；宠物/法宝/物品按 M5 排期接入后同链路复验

## 6. 备选方案记录（设计评审轮次的决策留档）

| 备选 | 内容 | 取舍 | 结论 |
|---|---|---|---|
| 仅 §4.7 四道闸（原稿） | manifest 断言只验“行存在” | 存在“行都在但编码细节错位”的理论缝隙 | 不够，升级 |
| B：解码回环 oracle | 移植 fight_protocol 解析器（~200 行）做输出自检 | 验“客户端视角的最终事实”，一次性锁死 wire 正确性与语义完整性 | **采纳（§4.7+§5）** |
| 回合流程全声明式脚本化 | 回合序列也配置化 | 回合流程只有一种，纯 YAGNI | 排除 |
| 录像 .fsrep 替代 B | 用录像语料替代解码器自检 | 录像不提供新解析器，编码自检仍需移植；但其“真实服务器输出”权威性优于自检 | **互补（§4.8）**：解码器一份代码两用，录像做行为参照与调试闭环（暂无官方样本，语料自有积累） |

## 附录 A · 技能内容解析链路（客户端源码实证）

核心结论：**客户端只认 id，所有表现资源都在客户端本地表里；服务端只发 id 和数值。**

### A.1 伤害 —— 服务端算，客户端只演
- 数值来源：`info_skill_config.lua.dec` 的 desc 公式（服务端职责，Go 侧 skills_data.json + EvalExpr）
- 下发：`4 加血,目标,-伤害,""`；血条必须配 `15 iHpPercent`（fighter.lua.dec:125 监听只认它）
- 客户端不做任何伤害计算，desc 文本仅 tooltip 展示

### A.2 状态 —— 服务端发字符串 id，客户端查本地状态表
- 下发：`50/51 增加/清除状态,目标,addon_id[,回合]` + `52 状态属性,…`（param_list 中像 fighter_id 的数字会被客户端替换为该单位名字，fight_protocol:437-445）
- 客户端查 `data/info/info_fight_status.lua.dec`：头顶图标（icon）、身上特效（effect_list → `fight_status/<id>.ani`）、公告文案（action_check_addon.lua.dec）
- **约束：addon_id 只能用状态表已有 key**（die/xuli/seal/yinshen/pojia/chaofeng/jiansu/kuangxue…共 150+）；发不存在的 id → 公告 `?id`、无图标无特效

### A.3 图标 —— 纯客户端本地
- 技能栏：`info_skill_config.lua.dec` 的 icon 字段（资源号，战击=91101）→ 本地图集；`67 技能列表` 只发 id
- 状态图标：同 A.2 状态表 icon 字段

### A.4 技能动画/特效 —— `13 放法` 是唯一开关，查战斗表现表
- 客户端查 `data/info/skill/client_skill.lua.dec`（fight.skill_config[id]）：`skill_effect`（特效资源号，如战击=11101 → 11101.ani）、`effect_type`（单体/多体，多体按 range 展开）、`skill_type`（目标/范围/指令/法宝，决定交互）
- 没有 13 → 不冲刺无特效；skill_id 不在表里 → 特效静默跳过（action_effect.lua.dec:87）
- `10 技能准备`（preprocess_skill）预加载特效资源，可选优化

### A.5 对服务端的含义
1. 服务端永远不发明 id：技能 id ∈ info_skill_config/client_skill，状态 id ∈ info_fight_status
2. “13 用 1110101”已验证成立（client_skill 表有完整动画配置）
3. M5 技能全量接入时的效果键名以状态表 key 清单为准；4.6 的导出校验把该约束机制化
