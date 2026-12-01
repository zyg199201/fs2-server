# 灵兽触发技收编：数据驱动触发钩子 设计文档

日期：2026-12-02
分支：feature/go-content-chain
状态：待批准

## 1. 意图与为什么

M5 之后角色技能效果引擎全量可用，灵兽/法宝主动技 97+48 条已挂 effect_defs、战斗链路（T7）已通。剩余真缺口：**灵兽触发类技能不生效**——11 条 special（减速/复仇/悔梦/暗渡/沉梦/灭灵及高级版）、1 条 swap_hp（灵魂隔断）、58 条 passive_trigger（保佑/反震/同仇敌忾/流芳等）。它们全部走 defense 兜底（安全但无效果）。

根因：这些技能的本质是「**在某事件发生时有几率执行一段效果**」，引擎只有主动施放一条路径，没有事件触发改道机制。

本次收编：引擎新增数据驱动触发钩子，把上述 70 条按 desc 挂成数据，真实生效、可审计。

## 2. 目标 / 非目标 / 反目标

**目标**
1. EffectDef 新增 `trigger` 类型，引擎在 6 个事件点统一 fireTriggers。
2. 12 条 special/swap_hp 主动缺口全部真实生效。
3. 58 条 passive_trigger 全部真实生效（其中 ~13 条暴击类走属性注入，不用钩子）。
4. 全部走 skills_data.json 数据 + why_impl 注记，客户端状态映射补齐。
5. build/vet/test 三套全绿，新增引擎单测 + 端到端集成测试。

**非目标**
- passive_stat 54 条、passive_immune 3 条维持 defense 兜底，不动。
- hero 侧现有硬编码被动钩子（passiveOnDamage 里的 113040/111060/111090/113110/112070/113060）不重构进数据。
- 不追基线未公开的数值口径；desc 缺失的持续回合沿用 SUMMON_DEFAULT_TURNS=3 缺省。

**反目标**
- 触发体绕过四道咽喉（emitDamage/emitHeal/emitMP/applyState）各自为政。
- 触发互递归打爆调用栈（复仇触发 emitDamage → 再进咽喉 → 再触发复仇）。
- 不可审计的硬编码全量 dispatch 回潮。

## 3. 约束

- 技能引擎已有架构：EffectDef JSON → applyEffect switch 收口 → 目标几何（fighttargets.go）→ per-level 公式索引。触发体系必须同构，不另起炉灶。
- **灵兽技能表有两个集合**：`SummonInstance.Skills`（wield 出战槽，fighthandler.go:102 主动施放校验用）与 `SkillLib`（技能库，handlers/summon.go:260）。被动触发技大多只存在 SkillLib，触发源必须取 **SkillLib ∪ Skills 双集合**，base id 去等级后缀后查 by_id（归一逻辑复用 resolveUnitSkill 现有套路）。
- **暴击判定补全（用户已拍板）**：服务器当前无暴击掷骰，但数据底子齐全——灵兽存档有 PhyBaoji/MagicBaoji（state.go:100），客户端协议有 phy_baoji_rate/magic_baoji_rate/iWuliBaojidu/iKangWuliBaoji（rpc.cfg:311-321，net/summon.lua:87,291）。客户端源里无换算公式（率是服务端算好下发的派生属性），基线桩给常数 5。引擎补真实掷骰，率换算集中单函数用近似口径（见 §6.5），日后续有官方公式只改一个函数。
- **灵兽离场只有死亡离场一条路**（逃跑立即 FinishFight 收场、无替换机制）：leave 事件接线在死亡离场点，与 death 同点先后触发。
- skills.json 审核表属他人 WIP，一律不动；全部修改走 merge_effectdefs.py 的覆盖层。
- Go 公式求值已有 `^` 幂运算、#k 变量、per-level 索引解析，触发几率公式直接复用。

## 4. 备选方案

- **A. 数据驱动触发钩子（已选）**：EffectDef 扩 trigger 类型，引擎 6 事件点 fireTriggers，管道把 70 条按 desc 映射成数据；数据表达不了的大型动作留 Go 特化钩子。与 M5 架构同构、可审计、后续新触发技不改引擎。
- **B. 硬编码 dispatch 表（否决）**：map[技能id]→Go 函数，基线 stub_login.py 风格。实现直接，但 70 条全写死、不进数据表、注记体系割裂，且与 A 相比长期维护成本更高。
- 用户选定：A。

## 5. 现状锚点（已核实）

| 事实 | 位置 |
|---|---|
| 咽喉⑦被动钩子（hero 硬编码） | fighteffect.go:1807 passiveOnDamage |
| 死亡后置钩子（on_death 状态触发） | fightturn.go:650 |
| castPlan 后置钩子（tick 致死） | fightturn.go:418 |
| 灵兽/法宝技能路由 | fighthandler.go:224 resolveUnitSkill，UnitStateSource.SkillList |
| EffectDef switch 收口 | fighteffect.go applyEffect / runEffectDefs |
| 效果数据管道 | fs2_emu_dev/tools/merge_effectdefs.py（SUMMON_OVERRIDES 同款覆盖层模式） |
| 状态名→客户端键 | statusmap.go（217 条映射 + 英文键直通） |
| 公式求值 | skill_engine.go（幂运算已通） |

58 条 passive_trigger 触发形态分布（去重核实）：入场 ~14、离场 ~9、死亡 ~8、受击 3、命中 ~8、常驻暴击属性 ~13、特例 3（显圣/下凡/施技触发）。

## 6. 设计

### 6.1 EffectDef 扩展：trigger 类型

```json
{
  "type": "trigger",
  "on": "hit | attacked | enter | leave | death | round | cast",
  "chance_formula": "#f[0.5^(#k(iJingjie)-5)*75]",   // 持有者 scope 求值；缺省 100
  "cast_of": ["魂殇", "荒歌"],                        // 仅 on=cast：命中的技能名白名单
  "effects": [ {"type": "...", ...} ]                 // 触发体：复用全部现有效果类型
}
```

事件语义：
- `hit`：本技能持有者**造成**伤害后（攻击侧）。
- `attacked`：持有者**受到**攻击后（受击侧）。
- `enter`：灵兽登记上场（含战斗开始已在场）。
- `leave`：死亡离场/逃跑/被替换下场的非死亡离场（死亡离场同时也会发 death，两者都挂的技按 desc 只挂一个）。
- `death`：持有者死亡时。
- `round`：每回合开始。
- `cast`：持有者施放 cast_of 白名单技能时（施法者自身触发）。

### 6.2 触发上下文专用原语（最小集）

触发体的子效果复用现有类型（damage/buff/debuff/control/dot/heal），另补 4 个吃事件上下文的原语，避免公式里塞临时变量：

| 原语 | 事件 | 语义 |
|---|---|---|
| `{"type":"reflect","pct":25}` | attacked | 反弹所受伤害的 pct% 给攻击者（走 emitDamage 咽喉，不触发对方受击钩子防互递归） |
| `{"type":"heal_pct_of_damage","pct":50,"target":"master"}` | hit | 为主人回复当次伤害 pct% 气血（暗渡） |
| `{"type":"mp_drain_pct_of_damage","pct":50}` | hit | 目标额外损失当次伤害 pct% 法力（灭灵） |
| `{"type":"swap_hp","chance_formula":"..."}` | 主动技 | 灵魂隔断：掷几率后对换施法者与目标灵兽的气血比例（新主动效果类型，走 applyEffect switch） |

触发体目标寻址扩展 targetSpec：`"attacker"`（事件攻击者）、`"master"`（灵兽主人）、`"self"`（已有）。

### 6.3 fireTriggers：统一触发入口

```go
func (e *engine) fireTriggers(fid int32, event string, tctx *TriggerCtx)
```

- TriggerCtx 携带：Dmg（当次伤害值）、Physical、Attacker（对侧单位）、SkillName（cast 事件）。
- 数据源：遍历 fid 的技能表（**SummonInstance.SkillLib ∪ Skills 双集合**，base id 去等级后缀归一），取 by_id 条目 effect_defs 中 `type==trigger && on==event` 的条目；单位登记时一次性收集缓存到引擎侧 map，战斗中不重复遍历。
- 每条：chance_formula 用持有者 scope（holderScope 同款）求值 → clamp 0~100 掷骰 → 命中则 runEffectDefs 递归执行 effects（走四道咽喉，Depth 限深防互递归）。
- 特化钩子优先：SPECIAL_TRIGGERS map[baseID]func——重生（几率递减）、显圣（随机联动已持有的威慑/保佑）、下凡（监听入场技被触发获得瞩目）在 Go 实现、why_impl 注记声明；**同仇敌忾（召唤替补真实上场）** 见 §6.9。
- 防重入：fireTriggers 内 fireDepth>2 直接 return。

### 6.4 事件点接线

| 事件 | 接线位置 |
|---|---|
| hit / attacked | passiveOnDamage（咽喉⑦）末尾追加：fireTriggers(attacker,"hit",ctx) + fireTriggers(target,"attacked",ctx)。reflect 内部走 emitDamage 直连不回咽喉⑦，天然断递归；另加 fireDepth 双保险 |
| enter | 灵兽登记上场处（UnitSummon 登记 + 开战已在场的灵兽）；延迟到首个回合开始统一 fire，避免在登记中途回放流写乱 |
| leave | 死亡离场（leave 与 death 同点先后触发：leave 效果在单位从客户端移除前发，death 效果在其后；逃跑/替换场景引擎不存在，注记声明） |
| death | fightturn.go:650 死亡后置钩子处，与 on_death 状态触发并列 |
| round | 回合开始钩子处 |
| cast | skillHandler resolveSkill 成功后：按施放技能名查施法者 trigger(on=cast, cast_of 含该名) |

### 6.5 暴击引擎补全 + 暴击类 13 条属性注入

**体系属性键（客户端 data_prop_rule.lua 确认，物理法术各一套）**：

| 键 | 语义 | 来源 |
|---|---|---|
| iWuliBaoji / iFashuBaoji | 物理/法术暴击等级 | 灵兽存档 PhyBaoji/MagicBaoji + stat_mod 注入 |
| phy_baoji_rate / magic_baoji_rate | 物理/法术暴击率(%) | 服务端由等级换算（近似公式，单函数可替换） |
| iWuliBaojidu / iFashuBaojidu | 物理/法术暴击程度（暴伤加成%） | stat_mod/buff 注入（怒目/灵犀） |
| iKangWuliBaoji / iKangFashuBaoji | 目标抗暴击 | 体系占位，缺省 0，注记声明 |

**引擎实现**：

1. **率换算（单函数，集中可替换）**：`baojiRate(lv) = lv*100/(lv+1500)`（clamp 0~75）。量级校准：lv≈79 → 5%（对齐基线 402 桩常数）；desc 量级（奇袭高级版≈等级 31、装备叠加数百）落在个位数~几十百分比。**此公式为发明口径**，why_impl 与头注释声明，拿到官方公式后只改此函数。
2. **伤害链掷骰**：emitDamage 咽喉内在基础伤害算出后、减免前掷骰（物理伤害用物理率、法术用法术率，按 skill 属性分轨），命中则伤害 ×`(1.5 + 程度/100)`，程度缺省 0 → 基础倍率 1.5×（发明口径注记）。飘字 addition_list 带「暴击」标记（客户端 add_float_tip string.find 命中放大显示——协议已有，补真实置位）。
3. **灵兽属性快照**：summonAttrs 补 PhyBaoji/MagicBaoji 注入（存档字段现成，此前未带进战斗），派生率键同步进 402 面板下发（替换常数 5）。
4. **暴击类 13 条 stat_mod**：怒目/高级怒目/灵犀/高级灵犀挂程度（iWuliBaojidu/iFashuBaojidu），暴虎冯河/灵光一闪/狂怒/震爆挂等级+减攻，直取要害挂双程度。灵兽登记时一次性注入（同 §6.5 原方案），狂怒/震爆的「攻击/法术攻击降低10%」照常生效。
5. 目标抗暴击字段预留（iKangWuliBaoji），当前数据源无值恒 0，公式里保留位置不生效，注记声明。

### 6.9 同仇敌忾：替补灵兽真实上场（BattleState 扩展）

用户已拍板真实上场。改动分层：

1. **候选选择**：特化钩子从玩家灵兽列表（PlayerState 灵兽实例集合）选「排序靠前的」非出战、存活灵兽；无可选候选则触发落空。
2. **登记**：新 fighter_id = 灵兽实例 SummonID（与出战灵兽同一 id 空间，实例唯一不冲突）；`Ctx.RegisterAt(id, UnitSummon, 1, freeOrder)`——freeOrder 取我方现有最大 order+1；BattleState 从单数 `FightSummonID` 扩成 `Summons map[int32]*SummonInstance`（旧字段保留兼容收场回血）。
3. **帧同步（中途添加单位）**：触发发生在死亡后置钩子（回合结算内），62 添加战士帧 + 7/1/15 初始气血帧/2/8 包装必须拼进**当前回合的动作列表**（走 castPlan/addon 同一发射路径，不直接 sendPacket——与尸爆爆炸发伤害行同款）；66 可操作列表**整表重发**（T7 C2 口径：66 允许重发，6 独立命令不能拼错）。
4. **出手链路**：新单位下一回合起可被玩家指挥（66 已含它）；未指挥时同现有灵兽一样空过。
5. **收场持久化**：FinishFight 回血/落库覆盖 BattleState.Summons 全部实例（替补的战斗后血量也写回存档）。
6. **几率衰减**：同仇敌忾成功后本技几率 -20%（会话内状态）；替补经其它途径上场不存在，恒衰减即可，注记声明。
7. **风险与降级**：客户端对「战斗中途 62 添加单位」的支持无基线先例（stub_login.py 无此路径）；若真机验收发现客户端不渲染/无法指挥，降级为保守近似（触发只发注记日志不上场），注记声明，不影响其它 69 条。

### 6.6 数据管道（fs2_emu_dev/tools/merge_effectdefs.py）

- 新增 `TRIGGER_OVERRIDES: baseID → []Effect`（手工结构化，70 条逐条写，SUMMON_OVERRIDES 同款模式）——desc 自动分类不可靠（special 11 条就是自动分类失败进来的），全部人工按 desc 写，自动分类只用来输出核对清单。
- 新增 `merge_trigger_passives(data)`：遍历 pet 类 by_id，命中 TRIGGER_OVERRIDES 则挂载 effect_defs + 更新 why_impl（声明触发事件、几率口径、近似点）；返回挂载数并打印清单。
- swap_hp 的灵魂隔断挂主动 effect_defs（不是 trigger）。
- main 接入，重新生成 skills_data.json。

### 6.7 状态映射（statusmap.go）

新增触发产生的状态逐一核对 statusWireKey：已映射的直接用；无映射的补映射；客户端确无键的走英文键直通 + 头注释清单（保佑/瞩目/碧磷/血咒/中邪/重置/魔将/隐身/失魂等按实际命中为准）。

### 6.8 已知近似（why_impl 逐条声明）

- 暴击率换算 `lv*100/(lv+1500)` 与暴击倍率基础 1.5× 均为发明口径（官方公式不在客户端任何源文件、基线未实现），集中单函数可替换；目标抗暴击字段预留不生效。

- 天威「较小几率使魔族/魂族灵兽中邪」：单位种族字段若缺失则该子效果跳过并注记。
- 显圣「清除自身所有状态」：增益/减益全清，与基线逐状态口径若有出入注记。
- 重生「回复 200000 点」：desc 固定值直接用。
- 奇袭「解除隐身回合的攻击」：隐身状态标志由引擎 HasState 判定。
- 同仇敌忾/重生几率衰减：会话内状态，不持久化。

## 7. 测试策略

1. 引擎单测：fireTriggers 事件路由/几率掷骰边界/Depth 防互递归；reflect、heal_pct_of_damage、mp_drain_pct_of_damage、swap_hp 四原语；触发源 SkillLib ∪ Skills 归一；暴击率换算函数（边界值/对齐 5% 量级）/掷骰伤害放大/程度加成/物理法术分轨。
2. 数据校验：merge 后脚本自校验 70 条全部挂载、trigger def 字段合法（on 枚举/effects 非空）；Go 侧加载 skills_data.json 时对 trigger 类型断言不进主动施放 switch。
3. 集成测试（test/fight_test.go）：灵兽带反震被击反弹；复仇反击；暗渡命中回主人血；入场保佑上状态；死亡同仇敌忾替补登记 + 62/66 帧序列断言 + FinishFight 双实例落库；灵魂隔断对换气血比例；悔梦 cast 触发；暴击掷骰命中后伤害 1.5 倍+飘字「暴击」标记（钉住随机种子）。
4. 回归：现有 build/vet/test 全绿（被动技 defense 兜底路径不变）。

## 8. 留给构建者的部分

- TriggerCtx 结构与 fireTriggers 签名的内部细节。
- 事件点接线的具体函数名与插入行（按 §6.4 锚点自查）。
- 每条 trigger def 的 JSON 细节（desc 语义逐条落，口径歧义按保守近从并注记）。
- 单测用例的桩构造方式（沿用现有 test 桩）。

## 9. 验收清单

- [ ] 12 条 special/swap_hp 挂载生效，why_impl 更新
- [ ] 58 条 passive_trigger 挂载生效（13 条走 stat_mod）
- [ ] 引擎 6 事件点接线 + 防递归
- [ ] 暴击补全：率换算单函数 + 伤害链掷骰物理/法术分轨 + 1.5×程度倍率 + 飘字标记 + 402 面板真实率
- [ ] 4 个新原语 + 特化钩子（重生/显圣/下凡/同仇敌忾）
- [ ] 同仇敌忾替补真实上场：BattleState.Summons 扩展 + 中途 62/15/66 帧同步 + FinishFight 全实例落库
- [ ] 管道 merge_trigger_passives + TRIGGER_OVERRIDES 70 条
- [ ] 状态映射补齐 + 头注释清单
- [ ] 单测 + 集成测试 + 全量回归绿
- [ ] 提交（fs2_server 引擎 + fs2_emu_dev 管道/数据各一笔）
