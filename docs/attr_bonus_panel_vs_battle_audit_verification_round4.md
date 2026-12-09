# 属性加成专项审计 — 第四轮核验清单（按当前代码基线实测复核）

- **被核验文档**：`docs/attr_bonus_panel_vs_battle_audit.md`
- **核验基线**：A-1/A-2 已修复后的当前工作区（`combat_rules.go` 已有 `BattleEquipAttrs`）
- **核验方法**：
  1. 逐条回源码复核当前行号与实现（不依赖历史快照）；
  2. 写临时内部测试，用**可执行输出**做证据（测试已删除，`go vet .` 退出码 0，`go test .` 全量 ok 165.975s）；
  3. 生成「面板 495 全部键 vs 战斗 scope 全部键」全键交叉表。
- **判定口径**：**属实** / **已修复** / **修复未生效** / **误报** / **部分属实** / **新增**
- **核验日期**：2026-12-09

---

## 一、总览

| 编号 | 第四轮判定 | 一句话 |
|---|---|---|
| A-1 | ✅ **已修复（实测确认）** | 全部战斗属性键面板==战斗，交叉表零错位 |
| A-2 | ✅ **已修复（实测确认）** | 心法 6 条在面板与战斗完全一致 |
| A-3 | ✅ 属实（未修） | `iMingzhong` 仍无任何战斗消费方 |
| A-4 | ✅ 属实（未修） | `IsEnemyUnit` 闸仍在 `fighteffect.go:696` |
| A-5 | ❌ **修复未生效（严重）** | 改的是 `by_id`，运行时读 `by_group`，死键仍在 |
| A-6 | ✔️ 误报（维持） | `-1` 是收纳区；命名已澄清为 `NeidanStorageOwnerID` |
| A-7 | ✅ 已修复（实测确认） | 406/402 已叠加 `merged` |
| A-8 | ✅ 已修复（实测确认） | `handlers/xinfa.go:334` 已补 `sendEquipAttrs` |
| A-9 | ✔️ 误报（维持） | 升级/登录主路径都发 495 |
| A-10 | ✔️ 误报（维持） | 两键各 0 条；静默丢弃已加日志 |
| A-11 | ✅ 属实（未修） | 内丹百分比仍按裸 MaxHP/MaxMP 折算 |
| A-12 | ✅ 属实 | 灵兽面板与战斗同源，A-7 修复后已无例外 |
| A-13 | ✅ 部分属实（维持） | 敌方无面板成立；fabao 仅按钮/等级 |
| A-14 | ✅ 属实（未修） | 敌方 `iMingzhong` 仍无读取方 |
| A-15 | 🆕 **新增（严重）** | 两份技能数据副本无全量守卫，漂移已实际发生 |

**统计**：已修复 5、仍属实 6、误报 3、**修复未生效 1**、新增 1。

---

## 二、核心发现：A-5 的修复未生效

### 2.1 上一轮改了什么

`skills_data.json` 的 `by_id.1110301..1110305.effects_detail`：

```
by_id.1110301.effects_detail buff: {'attr': 'iWuliBaoji', 'value': 60}
by_id.1110302.effects_detail buff: {'attr': 'iWuliBaoji', 'value': 120}
by_id.1110303.effects_detail buff: {'attr': 'iWuliBaoji', 'value': 190}
by_id.1110304.effects_detail buff: {'attr': 'iWuliBaoji', 'value': 280}
by_id.1110305.effects_detail buff: {'attr': 'iWuliBaoji', 'value': 280}
```

### 2.2 运行时实际读什么

`skills_data.go:93-96`：

```go
func (d *SkillDataFile) EffectDefsOf(skillID string) []EffectDef {
	g := d.GroupOf(skillID)
	if g == nil {
		return nil
	}
	return g.EffectDefs
}
```

`skills_data.go:80-91` `GroupOf` → `d.ByGroup[skillID[:6]]` → `by_group.111030`。

`skills_data.go:39-41` 的注释明写：

```
// EffectDefs 结构化效果声明（M5.1 合并，仅 by_group 审核组有）：
// by_id 条目无此字段（经 ByGroup[id[:6]] 查组级声明，防两份数据漂移）。
```

### 2.3 `by_id.effects_detail` 在生产代码中零读取方

全仓 grep `effects_detail` / `EffectsDetail` 的非测试命中：**0**。
仅命中两个**测试**文件：`attr_panel_battle_parity_internal_test.go`、`xk_131_test.go`。

### 2.4 当前两份数据的状态

```
by_group.111030.effect_defs  buff: {'attr': 'iPhysicalCrit', 'value_by_grade': [60,120,190,280,280]}   ← 运行时用这份
by_id.1110301.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 60}                              ← 只有测试读这份
```

### 2.5 端到端实证

```
A5-RUNTIME 1110301 group-effect_defs buff attr="iPhysicalCrit" value_by_grade=[60 120 190 280 280]
A5-RUNTIME 1110305 group-effect_defs buff attr="iPhysicalCrit" value_by_grade=[60 120 190 280 280]
A5-E2E 运行时 buff 写入键 = "iPhysicalCrit"
A5-E2E *** 死键确认：写入 "iPhysicalCrit"，但 critLevel 只读 iWuliBaojiji/iWuliBaoji → 加成无效
```

### 2.6 写入侧与读取侧的键不匹配

| 环节 | 位置 | 键 |
|---|---|---|
| 写入 | `fighteffect.go:2997-3005`（`attrs[av] = int32(attrValue * int64(curLayers))`） | `iPhysicalCrit`（按 `p["attr"]` 原样写） |
| 状态层聚合 | `fightplan.go:912-930` `StateAttrMods` | 同键累加，**不做键名转换** |
| 读取 | `fightcrit.go:46-58` `critLevel` | 物理轨 `iWuliBaojiji` + `iWuliBaoji` |

`iPhysicalCrit` 在全部 Go 代码中零命中（含 `_test.go` 之外）。

**结论**：状态层确实挂上了「物理暴击等级」增益（客户端可能画图标），但暴击率计算读不到它 —— **玩家看到「加了暴击」，实际暴击率没变**。

---

## 三、A-15（新增）：两份技能数据副本缺少全量守卫

### 3.1 现有守卫覆盖范围

| 守卫 | 覆盖 | 能否发现祭剑漂移 |
|---|---|---|
| `xk_131_test.go:1367` `jl131EffectKeyFields` 比对 `by_id` vs 组级 | 仅 `131040`/`131080`/`131090`/`131100` | ❌ |
| `attr_panel_battle_parity_internal_test.go` | 只查 `by_id.1110301..1110305.effects_detail` 是否含 `iWuliBaoji` | ❌（只读 by_id，且方向相反） |
| 「每个 attr 必须有消费方」全量守卫 | **不存在** | ❌ |

### 3.2 风险

任何技能组只改一份副本，就会出现「测试通过、真机不生效」的静默失败，且不被任何测试发现。A-5 正是该风险的实例。

### 3.3 建议守卫

1. 每个 `by_group.*.effect_defs[*].attr` 必须能在 Go 侧找到消费方（或在显式白名单内）；
2. 每个组：`by_id.*.effects_detail[i]` 与 `by_group.<组>.effect_defs[i]` 的
   `type`/`attr`/`state`/`turns` 一致（把 `xk_131_test.go` 的比对从 4 组推广到全表）。

---

## 四、A-1/A-2 修复的实测确认

### 4.1 全键交叉表（真实建号基线）

构造：`LevelAttrs(60)`（`newuid.go:55` 的建号属性）+ 6 条心法 10 级 + 完整开战装配
（`BattleCritAttrs` / `GearHPMax` / `GearMPMax`，见 `fightflow.go:1627-1630`）。

```
=== 战斗属性键：面板 495 vs 战斗 scope ===
OK   iAttack        面板=1210  战斗=1210
OK   iDefence       面板=310   战斗=310
OK   iSpeed         面板=310   战斗=310
OK   iMingzhong     面板=300   战斗=300
OK   iQiangdi       面板=1200  战斗=1200
OK   iQiangshui     面板=1200  战斗=1200
OK   iQiangfeng     面板=1200  战斗=1200
OK   iQianghuo      面板=1200  战斗=1200
OK   iKangdi        面板=300   战斗=300
OK   iKangshui      面板=300   战斗=300
OK   iKangfeng      面板=300   战斗=300
OK   iKanghuo       面板=300   战斗=300
OK   iFashuChuantou 面板=310   战斗=310
OK   iFashuKangxing 面板=300   战斗=300
OK   iWuliBaojiji   面板=89    战斗=89
OK   iFashuBaoji    面板=79    战斗=79
OK   iWuliBaojidu   面板=0     战斗=0
OK   iFashuBaojidu  面板=0     战斗=0
A-1/C-8 血量上限 面板=12010 战斗=12010  一致=true
A-1/C-8 蓝量上限 面板=6010  战斗=6010   一致=true
```

**结论**：原「13 键面板涨、战斗不涨」已**不复存在**。剩余 DIFF 项全部是非战斗属性：
`iAbility`（排行榜用）、`iCash`/`iExp`/`iExpNext`/`iHp`/`iMp`/`iSchool`/`iGrade`/`iJingjie`
（走独立字段路径，不参与战斗公式）。

### 4.2 两个必须避开的测试构造陷阱

| 陷阱 | 现象 | 根因 | 正解 |
|---|---|---|---|
| **空属性表** | `iSpeed` 面板 20 vs 战斗 10；`iMingzhong` 面板 10 vs 战斗不存在 | 面板 `val(v, 10)` 有兜底；战斗 `st.Attrs` 缺键 → `AttrOf` 返回 `ok=false` | 用 `LevelAttrs(60)` 构造（含 `levelGrowAttrKeys` 全套） |
| **fighterID 与灵兽 ID 冲突** | 玩家属性表整张变成灵兽的（观测到假象「玩家 `iGrade=1`」） | `summonByID` 先于 `playerOfFID` 判断；`findSummon` 有 uid 升序兜底，会匹配到 `SummonID` 相同的灵兽 | 给玩家分配远离灵兽/法宝 ID 空间的 fighterID |

> 第二条值得单独留意：`Normalize()` 建的默认灵兽 `SummonID=1`，与英雄 `fighterID=UID` 在小 UID 时可能重叠。
> 生产环境灵兽 ID 由 `uid*100+i+1` 派生（`newuid.go:65`），不重叠；但**任何用小 UID 构造战斗态的测试都会踩到**。

---

## 五、新增发现：玩家受击方 `iGrade` 取不到（§10.6）

### 5.1 成因

| 环节 | 位置 | 情况 |
|---|---|---|
| 面板 | `CharAttributes` `{propIGrade, lv}` | 角色等级 |
| 存档 | `newuid.go:55` `LevelAttrs(60)` → `quest.go:320-323` `levelGrowAttrKeys` | **不含 `iGrade`** |
| 战斗读取 | `fighteffect.go:723`（物理免疫/破防）、`:746`（全抗） | `AttrOf(target,"iGrade")` → `ok=false` → `grade=0` |
| 公式 | `rate% = value^0.667 × 100 / (iGrade×1.5 + 20)` | 分母 `0×1.5+20 = 20` |

### 5.2 实测偏差

```
物理免疫值=100   减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=12.00%  偏差=6.25x
物理免疫值=500   减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=37.00%  偏差=2.03x
物理免疫值=1000  减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=58.00%  偏差=1.29x
```

### 5.3 影响面与对照

- 玩家作为受击方时，**物理免疫**（`iWuliMianyi`）与**全抗**（`iQuankang`）减伤率被高估，且面板显示值与战斗实际值严重不符；
- 敌方与灵兽**不受影响**：`fightflow.go:531`（灵兽）/ `:828`（敌方）显式写入了 `iGrade`；
- 建议：玩家战斗属性快照补入 `iGrade = st.Level`，或在 `fighteffect.go:723/746` 处对玩家回退到 `p.St.Level`。

---

## 六、文档表述层面的过时点

| 位置 | 原文 | 更正 |
|---|---|---|
| §1.1 / §1.2 A-1 | 「13 键面板涨、战斗不涨」 | 已修复，当前零错位 |
| §6「会刷新 495」表 | `handlers/home.go:483` | **不准**：`home.go:483` 是 `homeAccelerate` 函数定义处，该处只发 `iYuanBao` 单键，非全量属性重发；家园加速不影响战斗属性，不应列入 |
| §6「会刷新 495」表 | `login.go:1223` | 行号已变 → 当前 `login.go:1302`、`quest.go:401`、`handlers/equip2.go:202` |
| §6 心法重置行 | `handlers/xinfa.go:325` | 行号已变 → 清空 `:325` 附近，补发 `:334` |
| §5 玩家表 `iGrade`/`iJingjie` | 「参与破防免疫换算」 | 需补注：玩家 `st.Attrs` 不含这两键 → 见 §五 |
| §9.2 `go test .` = ok | — | ✅ 现成立：`ok fs2server 165.975s` |

---

## 七、逐条证据索引

| 条目 | 关键证据位置 |
|---|---|
| A-1/A-2 已修复 | `combat_rules.go` `BattleEquipAttrs`；`attr_panel_battle_parity_internal_test.go`；本轮交叉表输出 |
| A-3 仍属实 | `entergame.go:286`（面板）、`fightflow.go:822`（敌方）、`migrate.go:159`；`#k(iMingzhong)` 0 次 |
| A-4 仍属实 | `fighteffect.go:696` `IsEnemyUnit` 闸 |
| A-5 修复未生效 | `skills_data.go:80-96` `GroupOf`/`EffectDefsOf`；`skills_data.json` `by_group.111030.effect_defs`；`fightcrit.go:46-58` |
| A-6 误报 | `neidan_attr.go:14-17` `NeidanStorageOwnerID`；`handlers/neidan.go:70-72` |
| A-7 已修复 | `summon_payload.go:103-104`（`+ merged[...]`）；`handlers/summon.go:319-334`（`merged`） |
| A-8 已修复 | `handlers/xinfa.go:334` `sendEquipAttrs(a, st)` |
| A-9 误报 | `quest.go:401`、`login.go:1302`（`Normalize()` 后发 495） |
| A-10 误报 | `equip_rules.json` 两键各 0 次；`attrFields` 23 键；`entergame.go` 未知属性名日志 |
| A-11 仍属实 | `neidan_attr.go:40-52`（`sum.MaxHP`/`sum.MaxMP`） |
| A-12 属实 | `summon_payload.go:58-69` vs `fighttrigger.go:774-781` |
| A-13 部分属实 | `_offline/exported/game/fight/ui/fight_prop_wnd.lua.dec:3/80`（两套映射）、`:195-206`/`:457-471`（fabao 仅按钮/等级） |
| A-14 仍属实 | `fightflow.go:822` 写入；无 `AttrOf(...,"iMingzhong")` |
| A-15 新增 | `xk_131_test.go:1367`（仅 4 组）；`skills_data.json` 两份副本对比 |
| §五 新增 | `quest.go:320-323`、`fighteffect.go:723/746`、`fightflow.go:531/828` |

---

## 八、遗留待确认

1. 玩家 `iGrade` 的正确口径：补入属性表 vs 减伤处回退 —— 需与数值设计确认；
2. 祭剑应写 `iWuliBaoji` 还是同时写 `iWuliBaojiji`（`fightcrit.go:49` 物理轨**求和**兼容两者，
   同写会双计）；
3. `by_id.effects_detail` 是否继续保留（审计镜像，但极易与运行时源漂移）；
4. A-3/A-4/A-11/A-14 的产品口径（与上一轮相同，仍未决）。

---

*本清单为只读审核产物，未修改任何产品代码。临时测试文件 `zz_audit_check_test.go` 已删除；
`go vet .` 退出码 0；`go test .` 全量通过（165.975s）。*
