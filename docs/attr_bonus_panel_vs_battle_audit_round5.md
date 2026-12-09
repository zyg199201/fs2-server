# 属性加成专项审计 — 第五轮独立核验与修复方案

- **被核验文档**：`docs/attr_bonus_panel_vs_battle_audit.md`（主报告）
  及其两份核验清单 `attr_bonus_panel_vs_battle_audit_verification.md`（第三轮）、
  `attr_bonus_panel_vs_battle_audit_verification_round4.md`（第四轮）
- **核验原则**：**不采信上述三份文档内的任何结论**，全部条目回源码/数据实测复核
- **核验基线**：2026-12-09 当前工作区（`combat_rules.go` 已有 `BattleEquipAttrs`）
- **核验日期**：2026-12-09
- **修复授权**：用户 2026-12-09 拍板，P1 三项口径均选**方案 A**（见 §五）

---

## 一、逐条判定（实测）

| 编号 | 第四轮结论 | 第五轮实测判定 | 关键证据 |
|---|---|---|---|
| A-1 | 已修复 | **属实**（但漏了公式 scope 口径分裂，见 N-4） | `combat_rules.go:167-194` `BattleEquipAttrs` 全量合并；`fightflow.go:1236-1246` `baseAttrs` 叠加 |
| A-2 | 已修复 | **属实** | `xinfa_config.go:226-301` 21 键全部进入 `BattleEquipAttrs` |
| A-3 | 属实（未修） | **属实** | 全仓 `iMingzhong` 仅 4 处：`entergame.go:286`（面板）、`fightflow.go:822`（敌方写入）、`quest.go:321`（成长键）、`migrate.go:159`（导入）；`skills_data.json` 全文 **0 次** |
| A-4 | 属实（未修） | **属实** | `fighteffect.go:696-707` `IsEnemyUnit` 闸，注释明写「玩家/灵兽/法宝目标完全不变」 |
| A-5 | 修复未生效 | **属实（核心结论正确）** | `by_group.111030.effect_defs[1].attr = "iPhysicalCrit"`；`by_id.1110301.effects_detail[1].attr = "iWuliBaoji"`；`by_id.1110301` **无 `effect_defs` 字段**；运行时 `EffectDefsOf → GroupOf → ByGroup[id[:6]]` |
| A-6 | 误报 | **误报判定正确** | `neidan_attr.go:17` `NeidanStorageOwnerID = -1`；`handlers/neidan.go:70-72` 注释明确「收纳 owner，不是英雄属性槽」 |
| A-7 | 已修复 | **属实** | `summon_payload.go:103-104`、`handlers/summon.go:319-342` 均已叠 `merged` |
| A-8 | 已修复 | **属实** | `handlers/xinfa.go:334` 已补 `sendEquipAttrs(a, st)` |
| A-9 | 误报 | **误报判定正确** | `quest.go:394-402` 升级后 `Normalize()` → `BuildIAttribute(CharAttributes(st))`；`login.go:1246` `Normalize()` → `:1302` 发 495 |
| A-10 | 误报 | **误报判定正确** | `equip_rules.json` 中 `iKangWuliBaojidu`/`iKangFashuBaojidu` **各 0 次**；`attrFields` 23 键全部在 `prop_rule` 注册（实测 `prop_rule` 共 64 个属性名） |
| A-11 | 属实（未修） | **属实** | `neidan_attr.go:48-55` 取 `sum.MaxHP`/`sum.MaxMP` 裸值 |
| A-12 | 属实 | **属实** | 面板 `SummonPanelAttrs + NeidanBonus` vs 战斗 `registerSummonStatMods + NeidanBonus` 同源 |
| A-13 | 部分属实 | **部分属实判定正确** | `fight_prop_wnd.lua.dec` 仅 `hero_prop_mapping_rule`(:3) / `summon_prop_mapping_rule`(:80) 两套映射；`prop_mapping_rule` 全文 4 次（2 定义 + 2 使用）；fabao 仅 `btn_fabao`/`wnd_fabao_level` |
| A-14 | 属实（未修） | **属实** | `fightflow.go:821-823` 写入 `m["iMingzhong"]`，全仓无 `AttrOf(_, "iMingzhong")` 读取方 |
| A-15 | 新增（严重） | **方向对，根因描述错误** | 见 §二.1 |

**统计**：判定与第四轮一致 14 条；A-15 根因需修正；另新增 4 个文档未发现的缺陷（N-1~N-4）。

---

## 二、文档中被推翻 / 需修正的 6 处

### 1. A-15 根因描述错误（重要）

第四轮文档称「`by_id` 条目无 `effect_defs` 字段」。**实测不成立**：

- `by_id` 有 **1188 条**带 `effect_defs`；
- `by_group.*.effect_defs` 与同组 `by_id.*.effect_defs` 逐条比对（`type`/`attr`/`state`）：**0 处不一致**；
- `by_id` 内 `effect_defs` 与 `effects_detail` 同时存在的 **187 条**，两份声明逐条比对：**0 处不一致**。

真实的数据结构是**三份**：

| 数据 | 条数 | 运行时读取方 |
|---|---|---|
| `by_group.*.effect_defs` | 106 组 | `EffectDefsOf → GroupOf → ByGroup[id[:6]]`（hero 技能主路径） |
| `by_id.*.effect_defs` | 1188 条 | `summonSkillDataLookup → data.ByID[raw]`（灵兽 stat_mod 路径，`fighttrigger.go:698`） |
| `by_id.*.effects_detail` | 535 条 | **生产代码零读取方**（仅 `attr_panel_battle_parity_internal_test.go` 读） |

漂移真实存在，但发生在 `effects_detail`（审计镜像）与前两者之间，
而非文档所述的「`by_id` 无字段」。

### 2. A-5 修复建议不完整

文档建议「改 `by_group.111030.effect_defs[1].attr`」。但两份数据的**数值形态不同**：

```
by_group.111030.effect_defs[1]  value_by_grade: [60,120,190,280,280]   ← 运行时
by_id.1110301.effects_detail[1] value: 60                               ← 审计镜像
```

只改 `attr` 而不处理数值形态，1~3 级仍可能取错值。修复必须以 `by_group` 为权威。

### 3. A-1 修复引入公式 scope 口径分裂（→ N-4）

`BattleEquipAttrs` 全量并入 `baseAttrs` 后，装备/心法的 `iHpMax`/`iMpMax` 同时进入两条路径：

- `baseAttrs` → 公式 scope（`#k(iHpMax)` 在 `skills_data.json` 中有 **509 处**引用，`#k(iMpMax)` **93 处**）
- `GearHPMaxBonus` → `unitMaxHP`（`fightflow.go:1055`）

`unitMaxHP` 走 `p.MaxHP + p.GearHPMax`，不读 `baseAttrs`，血条**无双算**
（现有 `TestUnitMaxHPDoesNotDoubleCountBattleAttrs` 覆盖）。
但玩家 `st.Attrs` **永不含 `iHpMax`/`iMpMax`**（`newuid.go:46-47` 只写 `HPMax`/`MPMax` 字段，
`levelGrowAttrKeys` 与 `migrate.go` 均不写这两个键），
导致公式 scope 里玩家的 `iHpMax` = **仅装备心法加成**，不含等级成长的基础上限；
而灵兽 `summonAttrs`（`fightflow.go:527-529`）写的是完整 `iHpMax: s.MaxHP`。
**玩家与灵兽的 `#k(iHpMax)` 口径完全不同。**

### 4. §10.6 玩家 `iGrade` 缺失 — 结论正确但影响面被低估

实测确认 `levelGrowAttrKeys`（`quest.go:320-325`）不含 `iGrade`，`migrate.go` 也不写，
`st.Attrs` 永不含 `iGrade`/`iJingjie`。`fighteffect.go:723/746` 的
`AttrOf(target, "iGrade")` 对玩家恒 `ok=false` → `grade=0` → 分母 `0×1.5+20=20`。

文档只提了 `iWuliMianyi`/`iQuankang` 两处，但 `pofangMianyiRate` 的 `grade` 参数
还被 `iWuliPofang`（破防，`fighteffect.go:726-727`）复用；且 `skills_data.json` 中
`#k(iGrade)` 有 **1867 处**引用。

### 5. §6 面板刷新表的两处遗漏

- 第四轮已自我更正 `handlers/home.go:483`（实为 `home.go:511` 只发 `iYuanBao` 单键，非全量）。
- **两轮都漏了**：`login.go:369` 的 `st.Normalize()` 调用点在背包超限拒绝登录分支**之前**。
  `Normalize()` 会改写 `st.Attrs`（强系/法穿重算，`state.go:887-900`），
  若后续 `BagOverflow` 拒绝登录，需确认存档是否已被改写并落盘。

### 6. A-10「静默丢弃」描述过时

`entergame.go:350-354` 已加 `log.Printf("attr: 未知属性名 %q 被丢弃（未在 prop_rule 注册）", name)`，
不再「完全静默」。

---

## 三、文档完全未发现的 4 个缺陷

### N-1 灵兽 406 面板暴击等级漏旧键 `iWuliBaoji`（严重）

`summon_payload.go:103-104` 用 `merged["iWuliBaojiji"]` / `merged["iFashuBaoji"]` 叠加。
但实测灵兽 `stat_mod` 数据中 **12 处写的是旧键 `iWuliBaoji`**（非 `iWuliBaojiji`），
`summonAttrs`（`fightflow.go:536-538`）也把 `iWuliBaoji` 单独占位为 0。

战斗侧 `critLevel`（`fightcrit.go:49`）对物理轨**求和** `iWuliBaojiji` + `iWuliBaoji`，
所以旧键给的暴击等级在战斗中生效；但 406 面板只读 `iWuliBaojiji` →
**旧键给的暴击等级在面板上完全看不到**。A-7 的「修复」只覆盖了权威键。

### N-2 `iKangWuliBaoji`/`iKangFashuBaoji` 灵兽面板无栏位

`data_prop_rule.lua.dec:138-139` 注册了这两个键（「抗物理暴击度」/「抗法术暴击度」），
`neidan_config.go:75-76` 的 alias 也映射到它们，战斗侧 `fighteffect.go:674` 生效
（减伤上限 `maxKangBaojiPct = 75`）。但 402/406 均无对应字段 → 玩家堆了看不到。
与第四轮 §7 第 8 条列举的 4 个键同类，但文档漏了这两个。

### N-3 `iFashuKangxing` 对玩家是彻底死键（严重）

实测 `skills_data.json` 中 `#k(iFashuKangxing)` **0 处**引用，
唯一消费方 `fighteffect.go:701` 被 `IsEnemyUnit` 闸住。
这意味着玩家的法术抗性（心法 10020 两仪、`equip_rules.json` 的 `fakangji` 装备属性）
**完全无任何效果** —— 比 A-4 描述的「减伤被闸」更彻底。

### N-4 玩家 `#k(iHpMax)` 公式口径与灵兽不一致（严重）

见 §二.3。玩家 `st.Attrs` 缺 `iHpMax`/`iMpMax`，
导致 509 处 `#k(iHpMax)` 与 93 处 `#k(iMpMax)` 对玩家取到「仅装备心法加成」，
不含 `st.HPMax`（等级成长 200×等级）。灵兽走 `summonAttrs` 是完整值。

---

## 四、修复清单（用户已授权）

| 编号 | 修复内容 | 优先级 |
|---|---|---|
| A-5 | `by_group.111030.effect_defs[1].attr` 改 `iWuliBaoji`；`attr_panel_battle_parity_internal_test.go` 断言改为读 `EffectDefsOf`（真正运行时路径） | P0 |
| N-1 | `summon_payload.go` 的 `phy_baoji`/`magic_baoji` 同时叠加 `iWuliBaojiji` + `iWuliBaoji`（与 `critLevel` 求和口径一致） | P0 |
| A-15 | 新增全量守卫测试：① 每个 `by_group.*.effect_defs[*].attr` 在 Go 侧有消费方或显式白名单；② `by_id.*.effect_defs` 与 `by_group.*.effect_defs` 全表一致 | P0 |
| §10.6 | **方案 A**：玩家战斗属性补 `iGrade = st.Level`（与面板同源） | P1 |
| N-3 + A-4 | **方案 A**：移除 `fighteffect.go:696` 的 `IsEnemyUnit` 闸，改为「目标有非零防御/抗性快照即生效」 | P1 |
| N-4 | **方案 A**：玩家 `st.Attrs` 补 `iHpMax = st.HPMax`、`iMpMax = st.MPMax`（与灵兽同口径） | P1 |

### 实施要点（必须配套，否则引入新缺陷）

1. **N-4 补键必须同步 `growLevelAttrs`**：`quest.go:349-358` 遍历 `st.Attrs` **全部键**
   按 `levelHighGainAttrs`/`levelAttrGainDefault` 累加。若直接把 `iGrade`/`iHpMax`/`iMpMax`
   写进 `st.Attrs` 而不加保护，升级时会变成 `st.Attrs["iHpMax"] += 5`（与
   `st.HPMax += 200` 脱钩）、`st.Attrs["iGrade"] += 5`（与 `st.Level += 1` 脱钩），
   产生持续放大的偏差。**必须把这三个键加入 `levelCritAttrKeys`（跳过等级累加），
   并在 `Normalize()` 中按当前 `st.Level`/`st.HPMax`/`st.MPMax` 直接赋值**（幂等）。
2. **面板不受影响**：`CharAttributes` 的 `propIHpMax`/`propIMpMax`/`propIGrade`
   走 `st.HPMax`/`st.MPMax`/`st.Level` 独立字段，不读 `st.Attrs` 对应键；
   `mergeAttrBonus` 只累加 `EquipAttrBonus`/`XinfaAttrBonus` 的增量，不读 `st.Attrs`。
   故补键后面板值不变，仅战斗公式 scope 受益。
3. **`unitMaxHP` 不双算**：`unitMaxHP` 走 `p.MaxHP + p.GearHPMax`，
   不读 `baseAttrs`，补 `st.Attrs["iHpMax"]` 后血条上限仍只加一次。
4. **A-4 移除闸会影响战斗数值平衡**：玩家/灵兽的 `iDefence`/`iFashuKangxing`
   将真正提供通用减伤（`dmg * 2000 / (2000 + def)`）。这是用户拍板的口径，
   但需在复测中确认既有测试与数值表现。

---

## 五、用户拍板记录（2026-12-09）

| 待确认项 | 选项 | 拍板 |
|---|---|---|
| §10.6 玩家 `iGrade` 口径 | A = 战斗快照补 `iGrade = st.Level`；B = `fighteffect.go:723/746` 对玩家回退读 `p.St.Level` | **A** |
| N-3 + A-4 玩家防御/法抗 | A = 移除 `IsEnemyUnit` 闸，非零快照即生效；B = 保持现状 + 面板标注；C = 只修 N-3 死键 | **A** |
| N-4 `iHpMax` 公式 scope | A = `st.Attrs` 补 `iHpMax = st.HPMax`；B = 保持「仅加成」现状 | **A** |

---

## 六、第六轮补充核验（2026-12-09，修正第五轮 3 处误判）

用户对第五轮结论提出两点质疑，逐条回源码/数据实测后确认**用户正确**，
第五轮有 3 处判断错误，予以撤回/修正。

### 1. 命中公式只服务控制/状态类效果（用户纠正，正确）

实测 `hit_chance_formula` 所在效果 type 分布：

| type | 处数 |
|---|---|
| control | 67 |
| debuff | 33 |
| buff | 15（灵兽被动） |
| dispel | 9 |
| taunt | 9 |
| random_state | 5 |
| remove_state | 5 |

**全部为控制/状态类，无一在伤害类。** 命中率只决定控制技能能否控住敌方，
不影响伤害结算。

### 2. 撤回「玩家 `iJingjie` 缺失导致命中率算错」（第五轮误判）

实测引用 `iJingjie` 的 89 处命中公式：**hero 侧 0 处，灵兽侧 89 处**
（3615/8035/5095/3175 等 `kind=pet`）。

- 灵兽走 `summonAttrs`（`fightflow.go:530`）**有 `iJingjie`**，正常；
- hero 技能命中公式引用的是 `iGrade`（69 处），施法者 scope 已被
  `scope["iGrade"] = grade`（技能等级，`fighthandler.go:652`）覆盖，正常。

**结论：玩家不需要补 `iJingjie`，该项取消。**

### 3. N-2 表述修正：人物面板 vs 灵兽面板（用户纠正，正确）

用户截图确认人物面板**有**「抗物理暴击度」「抗法术暴击度」栏位。
第五轮把两类面板混为一谈，准确情况：

| 面板 | 栏位 | 数值来源 |
|---|---|---|
| 人物属性面板 | **有**（截图实证） | `combatCritPropNames`（`combat_rules.go:160-162`）只下发 4 个暴击键，**不含抗暴击**；`equip_rules.json` 的 `attrFields` 23 键亦不含 → **玩家侧无任何数值来源，恒为 0**（截图正是 0） |
| 灵兽 406/402 | **无**（`net/summon.lua.dec` 只有 4 个暴击字段） | 内丹能给 `iKangWuliBaoji`/`iKangFashuBaoji`（各 48 处），战斗侧 `fighteffect.go:674` 生效（上限 75%）→ **战斗生效但 406 看不到** |

### 4. A-11 范围修正：不是死键，是折算基数问题（第五轮误判）

第五轮称「stat_mod 有 18 处 Pct 死键」**不成立**。Go 实测：

- 灵兽 stat_mod 唯一 Pct 键是 `iHealInPct`（20 处）—— 本身即百分比语义，
  且 `fighteffect.go` 有消费方，**不是死键**；
- 内丹 Pct 键只有 **`iHpMaxPct`**（typeID 1009/2010/3012/4010 × 12 级 = 48 处，2%~50%）；
- **无** `iMpMaxPct`、**无** `iAttackPct` → `neidan_attr.go` 的
  `default: continue` **实际不丢任何东西**。

**真正的问题**：`iHpMaxPct` 折算基数用 `sum.MaxHP` 裸值，
**不含 stat_mod 的 `iHpMax` 绝对加成**（如神兽 910 圣血 +32106）。已按方案 A 修复。

### 5. `login.go:369` 落盘时序：实测无害，关闭该项

`PlayerOf`（`server.go:319-326`）返回内存对象；`Normalize()` 是**幂等重算**
（`state.go:887-900` 只在缺失时补 + 新增三行直接赋值），无累加。
拒绝登录不 `spawnActor` → 不落盘；服务端重启后改写丢失，下次登录重新
Normalize，结果一致。**无数据损坏风险，无需修复。**

---

## 七、第六轮修复（用户拍板方案 A）

### 内丹百分比折算基数（已实施）

**口径**：百分比作用于「当前总上限」而非裸值 —— 基数 = 裸值 + stat_mod 同键绝对加成。

| 位置 | 改动 |
|---|---|
| `neidan_attr.go:23-62` | `NeidanBonus` 新增 `statMods map[string]int64` 参数；`iHpMaxPct` 基数 = `sum.MaxHP + statMods["iHpMax"]`（`iMpMax` 同构）；未识别 Pct 键由静默丢弃改为记日志 |
| `fighttrigger.go:774`（战斗） | 传入 `mods`（`collectSummonStatMods` 结果） |
| `summon_payload.go:59`（406 面板） | 传入 `mods`（`SummonPanelAttrs` 结果） |
| `handlers/summon.go:323`（402 面板） | 传入 `mods`（`SummonPanelAttrs` 结果） |

三处同源，保证面板与战斗一致。

**验证**：`TestNeidanBonusPctBaseIncludesStatMods` —— 裸值基数 1000×2% = 20；
含 stat_mod +3000 后 (1000+3000)×2% = 80；多枚累加 17% → 680。
全量 `go test .` 通过（197.418s），`go vet` exit 0。

---

## 八、遗留待确认（本次不动）

1. A-3 / A-14 `iMingzhong` 死键：从面板移除 / 补命中公式消费方 / 标注「仅展示」。
   实测命中公式引用 `iMingzhong` **0 处**（命中走抗性 vs 强法/法穿模型），
   故堆命中属性**完全无效**，但不会导致「技能必中」错误。
2. 灵兽 406/402 是否新增抗暴击栏位（需客户端 `net/summon.lua.dec` 先行新增字段，
   纯服务端改动无效）。
3. 人物面板「抗物理暴击度 / 抗法术暴击度」恒为 0（无任何数值来源）：
   是否在 `equip_rules.json` 的 `attrFields` 增加这两个键以提供装备来源。

### 已关闭项

- ~~玩家 `iJingjie` 补键~~ —— 实测 hero 侧引用 0 处，取消。
- ~~`login.go:369` 落盘时序~~ —— 实测幂等无害，关闭。

---

## 九、第七轮：统一减伤基准（2026-12-09 用户拍板）

### 背景与实测

用户质疑方案 A 的双曲线公式 `dmg×2000/(2000+def)` 在灵兽侧严重失衡。实测存档证实：

| 单位 | iDefence/iFashuKangxing | 旧公式减伤 |
|---|---|---|
| 玩家（75 级） | 300~750 | 13%~27% |
| 灵兽（60 级，uid 100008） | 2253~4247 | **53%~68%** |
| 玄关敌方（原曲线） | 10~1600 | 0.5%~44.4% |

根因：`2000` 基数只为玄关敌方曲线（≤1600）校准过，而灵兽防御来自客户端宠物数值体系（量级「几千」），吃到怪物级坦度减伤。

### 用户拍板

1. **统一基准**：玄关敌方 / 灵兽 / 玩家三套体系共用一条线性公式 ——
   `减伤% = 属性值 × 100 / 20000`（0~20000 → 0%~100%），**封顶 75%**。
2. **玄关数值重标定**：旧曲线端点按 `conv(v) = round(20000·v/(2000+v))` 等效折算，
   保持原减伤手感不变。

### 实施

| 位置 | 改动 |
|---|---|
| `combat_rules.json` | 新增 `damageReduction: {basis: 20000, capPct: 75}`（数据驱动，缺失/非法启动报错） |
| `combat_rules.go` | 新增 `DamageReductionRules` 结构、validate、`DamageReductionPct(value)` 换算函数 |
| `fighteffect.go:693-713` | ②½ 减伤改走 `DamageReductionPct`，敌我同公式；双曲线口径废弃 |
| `xuanguan_enemy_rules.json` | defence/kang 五段重标定：[100,1395]/[1395,3333]/[3333,5714]/[5714,7500]/[7500,8889]，kang [0,952]/[952,2609]/[2609,4615]/[4615,6207]/[6207,7500] |
| `xuanguan_enemy_internal_test.go` | `TestEnemyDamageReduction` 断言更新（def 2000 → 10% → 900）；新增 `TestDamageReductionBasis`（基准公式含 75% 封顶）；新增 `TestXuanguanDefenceRescaled`（JSON 端点必须等于旧曲线折算值，新旧减伤差 ≤1% 容差） |

### 新基准下的实际减伤

| 单位 | 防御值 | 减伤 |
|---|---|---|
| 玩家（75 级） | 300~750 | 1.5%~3.75% |
| 灵兽（60 级肉盾「如花」） | 4247 | 21.2% |
| 玄关敌方（境界 5 折算后） | 7500~8889 | 37.5%~44.4%（与旧手感一致） |
| 封顶 | ≥15000 | 75% |

boss `scale=1.5` 为乘法缩放，重标定后同样生效（境界 5 boss 防御 13334 → 减伤 66.7%），保持「首领更硬」的原语义。

### 守卫

- `TestXuanguanDefenceRescaled` 把旧曲线端点硬编码为对照表，任何人再改
  `xuanguan_enemy_rules.json` 的 defence/kang 而不同步更新对照表，测试即失败 ——
  防止「改公式忘改数值」的难度漂移再次发生。
- `TestDamageReductionBasis` 锁死线性基准与 75% 封顶行为。
