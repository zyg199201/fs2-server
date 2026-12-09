# 封神2 属性加成「面板 vs 战斗」一致性专项审核报告

- **审核对象**：`E:\封神2\fs2_server`（Go module `fs2server`）
- **审核范围**：**角色（玩家英雄）、敌方单位、灵兽** 的各类属性加成——装备、心法、内丹、技能/状态被动——**是否既显示在客户端面板上、又在战斗中真实生效**
- **审核性质**：**只读**。未修改 `fs2_server` 下任何已跟踪产品代码；验证用临时测试文件已在交付前删除（见 §9.3）
- **审核日期**：2026-12-09
- **关联文档**：《战斗 RPC 推送与头顶 HP/MP 显示审核报告》`docs/combat_rpc_hpmp_audit.md` —— 本专项与它**共享同一个根因**：同一个「属性/上限」在代码里存在多套口径，各处各取其一
- **证据基线**：临时内部测试 `zz_tmp_attr_audit_internal_test.go`（本次审核自建，交付前删除），可执行输出见 §三 各条的「证据」小节
- **修复状态（2026-12-09 第二轮）**：**A-1 / A-2 已修复**（`combat_rules.go` 新增 `BattleEquipAttrs`，装备 + 心法加成不再按「暴击专用」白名单裁剪，全量并入战斗侧属性快照）；本方已用独立回归测试 `TestPanelAndBattleShareXinfaBonusKeys` 复验「面板 == 战斗」，并确认与 C-8 的 `GearHPMax` **无双算**。详见 `docs/combat_rpc_hpmp_fix_reaudit.md` §7.5。**A-3…A-14 仍开放**。
- **核验修订（2026-12-09 第三轮）**：逐条回源码/客户端复核后，**A-6 / A-9 / A-10 判定为误报**；A-1 的「装备 22 键」应为 **23 键**，且 C-8 后当前只剩 **11 键**不生效；A-13 的「hero/summon/fabao」括注应为「hero/summon，fabao 仅按钮/等级」；§6「内丹炼化不刷新 406」不成立。逐条证据见 `docs/attr_bonus_panel_vs_battle_audit_verification.md`。以下原文保留，修订点以「【核验修订】」标注。
- **第四轮审核（2026-12-09，本轮）**：以**当前代码基线**（A-1/A-2 已修复后的工作区）重新逐条实测复核，结论落盘 `docs/attr_bonus_panel_vs_battle_audit_verification_round4.md`。**重大更正：A-5 的「修复」并未真正生效** —— 上一轮只改了 `skills_data.json` 的 `by_id.*.effects_detail`，而运行时读的是 `by_group.*.effect_defs`，后者仍写死 `attr="iPhysicalCrit"`（死键），祭剑的物理暴击等级加成**至今仍然无效**。A-1/A-2 经可执行回归复验**确认已修复**（全部战斗属性键面板==战斗）。本轮新增 A-15（两份技能数据副本漂移无守卫）等条目，详见 §十。

> **专项目标**（2026-12-09 追加）：逐类核对**角色、敌方单位、灵兽**的各类属性加成——装备、心法、内丹、技能/状态被动——**是否既显示在客户端面板上、又在战斗中真实生效**。
> **结论一句话（第四轮审核后的最终版）**：**灵兽侧是全项目最干净的一段（面板与战斗同源，且 A-7 修复后已无例外）；玩家侧的装备/心法错位（A-1/A-2）已经修复，实测交叉表零错位；但仍有一处「承诺了却没生效」的硬缺陷——祭剑的物理暴击等级加成（A-5）因数据改错了副本而至今无效，另有 4 处加成的属性键在战斗里根本没有消费方。**

> 🔴 **第四轮审核要点（2026-12-09）**：
> 1. **A-5 的「已修复」不成立** —— 上一轮改的是 `skills_data.json` 的 `by_id.*.effects_detail`，
>    而运行时读 `by_group.*.effect_defs`，后者仍是死键 `iPhysicalCrit`。祭剑暴击加成**至今无效**。
> 2. **A-1/A-2 实测确认已修复** —— 26 个战斗属性键面板==战斗，血蓝上限亦一致。
> 3. **新增 A-15**：技能数据两份副本缺全量守卫，是 A-5 能「改了不生效还不被发现」的根因。
> 4. **新增发现**：玩家 `st.Attrs` 不含 `iGrade` → 受击方免疫/全抗减伤率按 `grade=0` 代入，
>    实测偏差最高 **6.25 倍**（详见 §10.6）。
>
> 完整第四轮判定见 **§十**；逐条证据见 `docs/attr_bonus_panel_vs_battle_audit_verification_round4.md`。

## 一、结论摘要

### 1.1 一句话结论

> **【第四轮审核定稿】** **灵兽侧是全项目最干净的一段（面板与战斗完全同源，A-7 修复后已无例外）；玩家侧原 A-1/A-2 的「13 键面板涨、战斗不涨」已修复并经实测确认（26 键交叉表零错位）；但 A-5「祭剑物理暴击等级」因改错了数据副本而至今无效；另有 3 处加成的属性键在战斗里根本没有消费方（命中、法术抗性、「祭剑」暴击等级）。**

**【第四轮审核定稿】**

**灵兽侧是全项目最干净的一段（面板与战斗完全同源，A-7 修复后已无例外）；玩家侧原 A-1/A-2 的「13 键面板涨、战斗不涨」已修复并经实测确认（26 键交叉表零错位）；但 A-5「祭剑物理暴击等级」因改错了数据副本而至今无效；另有 3 处加成的属性键在战斗里根本没有消费方（命中、法术抗性、「祭剑」暴击等级）。**

根因是 `combat_rules.go:176-212` 的 `BattleCritEquipAttrs` 用了一份**「暴击专用」白名单**（10 个键）来裁剪装备+心法的全部加成：面板侧 `entergame.go:303-304` 全量合并，战斗侧 `combat_rules.go:203-207` 把白名单外的键 `delete` 掉，`fightflow.go:1043-1072` 的 `baseAttrs` 因此只拿到 `st.Attrs` + 这 10 个键。

> **【第四轮修订】** 上段描述的是**修复前**的根因。当前 `combat_rules.go` 已改为 `BattleEquipAttrs`（全量合并，不再按白名单裁剪），
> 面板与战斗共用同一合并入口，该错位已消除。**当前根因见 §10.3（A-5 改错数据副本）与 §10.6（玩家 `iGrade` 缺失）。**

### 1.2 问题清单（按严重级别排序）

| 编号 | 级别 | 标题 | 位置 | 影响（一句话） |
|---|---|---|---|---|
| **A-1** | ~~严重~~ ✅已修 | ~~玩家装备/心法的攻击·防御·速度·五行·血蓝上限共 13 个属性键，面板显示但战斗完全不生效~~ | `combat_rules.go` `BattleEquipAttrs` | **【第四轮：实测确认已修复，26 键交叉表零错位】** |
| **A-2** | ~~严重~~ ✅已修 | ~~心法 21 条映射只有 8 条进战斗~~ | `xinfa_config.go:226-301` | **【第四轮：实测确认已修复】** |
| **A-3** | 严重 | 玩家的「命中」`iMingzhong` 是**纯面板键**，战斗里零消费 | `entergame.go:283`；全仓无 `AttrOf(fid,"iMingzhong")`；`#k(iMingzhong)` 引用 0 次 | 面板显示命中值，战斗命中判定与它无关 |
| **A-4** | 严重 | 「防御」`iDefence` 与「法术抗性」`iFashuKangxing` 的通用减伤**只对敌方生效** | `fighteffect.go:696-703`（`IsEnemyUnit` 闸） | 玩家/灵兽面板的防御与法抗**不提供任何通用减免** |
| **A-5** | 严重 | 「祭剑」等 5 个技能的物理暴击等级写在**无消费方的键** `iPhysicalCrit` 上 | `skills_data.json` 1110301-1110305；`fightcrit.go:46-58` | 技能描述的「物理暴击等级 +60/+120/+190/+280」**完全无效** |
| **A-15** | 严重 | 🆕 **【第四轮新增】`skills_data.json` 的 `by_id` 与 `by_group` 两份副本无全量守卫，漂移已实际发生** | `xk_131_test.go:1367` 仅覆盖 4 个 131 组 | A-5「改了但没生效」且不被任何测试发现 |
| **A-6** | 严重 | **英雄内丹（owner=-1）的属性既不在 495 面板、也不进战斗** | `handlers/neidan.go:360/380`、`neidan_attr.go:19-27`、`entergame.go:251-315` | 玩家把内丹装到英雄身上 → 属性一点不加、面板也不显示 |
| **A-7** | 一般 | 灵兽 406 的暴击等级只发裸值、402 的暴击程度只含 stat_mod **不含内丹** | `summon_payload.go:104-105`、`handlers/summon.go:319-332` | 内丹给的暴击在面板看不到，但战斗里已经生效 |
| **A-8** | 一般 | **心法重置（1457）后不重发 495 面板** | `handlers/xinfa.go:325`（对比 `:269` 学习路径有） | 重置心法后面板仍显示重置前的攻防/五行/暴击 |
| **A-9** | 一般 | 境界提升引起 `st.Attrs` 强系/法穿重算，但**不重发 495** | `state.go:754-756`、`state.go:829-841` | 升境界后面板强系/法穿要等下次登录才更新 |
| **A-10** | 一般 | 旧套装收集奖励的 `iKangWuliBaojidu`/`iKangFashuBaojidu` **既不在面板也不在战斗**（prop_rule 无此名 → 静默丢弃） | `equip_rules.json` collect 段各 18 条、`entergame.go:330-333` | 这部分套装奖励完全无效且无任何日志 |
| **A-11** | 一般 | 内丹 `iHpMax`/`iMpMax` 百分比折算基数用**裸 MaxHP**，与 stat_mod 加成不同源 | `neidan_attr.go:40-50` | 内丹百分比与 stat_mod 上限叠加后，面板/战斗口径再次分裂 |
| **A-12** | 提示 | （正面）灵兽面板与战斗属性**同源** | `summon_payload.go:58-69` vs `fighttrigger.go:774-781` | 全项目最干净的一段，A-7 是唯一例外 |
| **A-13** | 提示 | （边界）敌方**没有属性面板**对应物 | 客户端 `game/fight/` 166 文件里仅 `fight_prop_wnd`（hero/summon/fabao） | 敌方加成不存在面板/战斗错位 |
| **A-14** | 提示 | 敌方 `iMingzhong` present-but-unused | `fightflow.go:670` 设置，全仓无读取方 | 敌方命中属性是死键 |

> **【核验修订】** A-6 / A-9 / A-10 复核为误报（A-6 的 `-1` 是内丹收纳区；A-9 主路径有 495；A-10 当前两个键各 0 条）；A-1 的「装备 22 键」应为 23 键；A-13 的「hero/summon/fabao」应为「hero/summon，fabao 仅按钮/等级」。详见核验清单。

### 1.3 分布统计

| 级别 | 条数 | 有可执行证据 | 需真机 / 客户端 / 产品确认 |
|---|---|---|---|
| 严重 | 6 | 4（A-1、A-2、A-5、A-6） | 3（A-3、A-4 的数值影响量、A-6 的产品口径） |
| 一般 | 5 | 0 | 5 |
| 提示 | 3 | 0 | 3 |
| **合计** | **14** | **4** | **12** |

> **【核验修订】** 按复核结论：严重级应为 5（A-1~A-5），一般级 3（A-7/A-8/A-11），提示级 3（A-12~A-14）；A-6/A-9/A-10 为误报。总计仍 14 条。

### 1.4 修复优先级（速览）

| 顺序 | 问题 | 理由 |
|---|---|---|
| 1 | **A-1 + A-2**（玩家装备/心法不进战斗） | 影响面最大：13 个键 × 4 类装备 × 12 条心法，且直接决定战斗数值 |
| 2 | **A-5 + A-10**（数据里的死属性名） | 两处「数据有、服务端不认」的静默失败；修完加守卫测试可永久堵住同类 |
| 3 | **A-6**（英雄内丹无效） | 功能级缺失，玩家侧完全无反馈 |
| 4 | **A-3 + A-4 + A-14**（死键 / 被闸住的效果） | 需产品口径确认，但确认后改动都很小 |
| 5 | **A-7 + A-8 + A-9**（面板漏字段 / 面板不刷新） | 纯展示层，改动小、风险低 |
| 6 | **A-11** | 需数值口径确认，且要面板与战斗同批改 |
| 7 | **A-12 / A-13** | 正面结论，无需改动 |

> **【核验修订】** A-6、A-10 应移出修复队列（误报）；A-9 改为「加回归测试，不改代码」；A-5 保留；A-1/A-2 已修复。

---
## 二、口径测绘：两条属性链路

### 玩家属性链

```
面板（客户端可见）                              战斗（服务端权威）
──────────────────────────────────────────      ──────────────────────────────────────────
CharAttributes(st)                entergame.go:251
 ├ st.Attrs        （存档原值）                    baseAttrs(fid)              fightflow.go:1043
 ├ st.HPMax/MPMax  （等级成长）                     ├ p.St.Attrs（**同上，无加成**）
 ├ combatCritPropNames（4 暴击项）                  ├ p.BattleCritAttrs
 ├ + EquipAttrBonus(st)   entergame.go:303   ←─┐    │   = BattleCritEquipAttrs(st)  combat_rules.go:176
 └ + XinfaAttrBonus(levels) entergame.go:304  ←─┤    │   **只保留 10 个键**：
                                                    │     iWuliBaojiji/iFashuBaoji/iWuliBaojidu/
                                                    │     iFashuBaojidu/iKangWuliBaoji/iKangFashuBaoji/
                                                    │     iFashuChuantou/iFashuKangxing/iWuliPofang/iWuliMianyi
                                                    └ + StateAttrMods(fid)（战斗内状态层）
```

**关键断点**：面板把「装备 + 心法」的加成全量合并进去；战斗只保留 10 键白名单。两边**唯一的交集**是那 10 个暴击/穿透/破防/免疫键。

### 灵兽属性链（这条是对的）

```
面板：BuildSummonStructMapWith(st,s)   summon_payload.go:46
       ├ 实例裸值 s.MaxHP/s.Att/…
       ├ SummonPanelAttrs(s)  = stat_mod 增量（已激活技能）   fighttrigger.go:802
       └ NeidanBonus(st,summonID)  内丹增量                   neidan_attr.go:15
战斗：registerSummonStatMods(fs,fid,s,…) fighttrigger.go:758
       ├ stat_mod 增量  collectSummonStatMods(...)          fighttrigger.go:686
       └ NeidanBonus(st,summonID)  内丹增量                  fighttrigger.go:774
       → fs.SummonAttrMods[fid] → applyAttrMod 全键叠加       fighttrigger.go:667 / fightflow.go:1046
```

两个来源**完全同源**，且 `applyAttrMod` 是全键叠加（不受玩家那条白名单约束）。

### 敌方属性链

```
enemyAttrs(e)  fightflow.go:660   ← FightEnemy 快照（玄关职业化/斩妖配置写入）
 → enemySkillScope(fs,e)  fightflow.go:707
 → 敌方技能公式 scope
```

敌方**没有属性表**（设计 §3.3），属性只来自战斗配置快照；客户端也没有敌方属性面板（见 A-13），所以不存在面板/战斗错位。

## 三、玩家（角色）

### A-1 【已确认】装备/心法的 13 个属性键：面板显示、战斗完全不生效

> **【核验修订】** 装备实际 **23 键**（`attrFields` 23 键，6 个 `info_newequip_config_s*.lua.dec` 全部使用）；C-8 后 `iHpMax/iMpMax` 已进战斗上限，当前剩 **11 键**不生效。

**位置**

| 侧 | 位置 | 行为 |
|---|---|---|
| 面板 | `entergame.go:303-304` | `mergeEquipAttrBonus` + `mergeXinfaAttrBonus` → **全量合并** |
| 面板（装备） | `equip2_attr.go:13-66` | 基础属性 + 强化 + 镶金 + 宝石 + 套装收集，映射表 `equip_rules.json` 的 `attrFields`（22 键） |
| 面板（心法） | `xinfa_config.go:226-301` | 20 条心法 → **21 个属性键** |
| 战斗 | `combat_rules.go:176-212` | 先合并装备+心法（:182-192），再按 `keep` 白名单**删除**其余键（:203-207） |
| 战斗取值 | `fightflow.go:1043-1072` | `baseAttrs` = `p.St.Attrs` + `p.BattleCritAttrs` |

**受影响的 13 个键**（装备 22 键与心法 21 键的差集）：

```
iAttack  iDefence  iSpeed  iHpMax  iMpMax
iQiangdi  iQiangshui  iQiangfeng  iQianghuo
iKangdi   iKangshui   iKangfeng   iKanghuo
```

**证据**（临时测试 `zz_tmp_attr_audit_internal_test.go`）

```
ATTR-A1 面板 iAttack = 110 / iDefence = 60 / iSpeed = 30 / iHpMax = 10 / iMpMax = 10（心法 10 级）
ATTR-A1 战斗快照键 = map[iFashuChuantou:10 iWuliBaojiji:10]
ATTR-A1 战斗快照**不含** iAttack（面板有、战斗无）
ATTR-A1 战斗快照**不含** iDefence（面板有、战斗无）
ATTR-A1 战斗快照**不含** iSpeed（面板有、战斗无）
ATTR-A1 战斗快照**不含** iHpMax / iMpMax（面板有、战斗无）

ATTR-A2 战斗 iAttack = 100, iDefence = 50      ← fs.Attrs() 实际取值
ATTR-A2 面板 iAttack = 110, iDefence = 60
ATTR-A2 **面板 iAttack(110) ≠ 战斗 iAttack(100)**
ATTR-A2 **面板 iDefence(60) ≠ 战斗 iDefence(50)**

ATTR-A4 EquipCollectBonus = map[iAttack:25]      ← 装备套装收集奖励
ATTR-A4 面板 iAttack = 125（裸值 100）
ATTR-A4 战斗快照 = map[]                        ← 空！装备加成的攻击一条都没进战斗
ATTR-A4 战斗快照**不含** iAttack
```

**这些属性在战斗里本来是干什么的**（证明「不生效」是实打实的损失）：

| 属性 | 战斗消费方 |
|---|---|
| `iAttack` | 普攻伤害 `fighthandler.go:142-143`、技能公式 `#k(iAttack)`（skills_data.json 大量引用）、破甲按攻击 5% 叠层 `fighteffect.go:2937-2948` |
| `iDefence` | 技能公式 `#k(iDefence)`（**48 处**引用）、敌方减伤曲线 `fighteffect.go:698` |
| `iSpeed` | 出手顺序排序 `fightturn.go:1211/1266-1267`、`fighttargets.go:697` |
| 五行强弱/抗性 | 命中公式 `fighteffect.go:429-446`（`#k(iQiang*)` / `#k(iKang*)`） |
| `iHpMax`/`iMpMax` | 血蓝上限 `hpMaxWithMods`/`mpMaxWithMods` `fightflow.go:948-990`、百分比分母 |

**影响范围**

- 只要玩家身上有**任意一件**带攻击/防御/速度/五行/血蓝上限的装备，或学了**任意一条**基础心法（10001-10012），面板与战斗就必然对不上
- 数值差随养成进度单调放大；面板越强，战斗里的实际表现越「纸片」
- 五行强弱/抗性是**命中公式**的直接输入 → 装备的五行属性连「面板显示的命中率」都不是真的

**修复建议**

把「战斗消费方全集」与「纯面板字段」显式分开，而不是用「暴击专用」白名单：

1. `baseAttrs`（`fightflow.go:1043`）在 `p.St.Attrs` 之上，直接合并 `EquipAttrBonus(p.St)` + `XinfaAttrBonus(p.St.Xinfa.Levels)`（与面板同源），白名单只用于**排除**纯展示字段；
2. 或把 `battleCritAttrKeys`（`combat_rules.go:153`）扩成「战斗消费方全集」，并让 `hpMaxWithMods`/`mpMaxWithMods` 也接受装备/心法的 `iHpMax`/`iMpMax` 基数；
3. 无论哪种，都应新增《战斗 RPC 推送与头顶 HP/MP 显示审核报告》§4 建议的 `BattleHPMax/BattleMPMax` 单一真值源，否则 C-8/C-1/C-2/A-1 会各自分叉。

### A-2 【已确认】心法 21 条映射只有 8 条进战斗

**位置**：`xinfa_config.go:226-301`（21 条映射） vs `combat_rules.go:151-157`（白名单 6 键）+ `:198-202`（追加 4 键）

| 心法 | 属性键 | 进战斗？ |
|---|---|---|
| 10001 乾坤 / 10002-10005 强系 / 10006 刚毅 / 10007-10010 抗系 | `iAttack` / `iQiang*` / `iDefence` / `iKang*` | ❌ |
| 10011 紫薇 | `iHpMax` + `iMpMax` | ❌ |
| 10012 凌波 | `iSpeed` | ❌ |
| 10013 器定 / 10014 寸芒 / 10015 破军 / 10016 神佑 | `iWuliBaojiji` / `iWuliBaojidu` / `iWuliPofang` / `iWuliMianyi` | ✅ |
| 10017 飞霜 / 10018 乘风 / 10019 残月 / 10020 两仪 | `iFashuBaoji` / `iFashuBaojidu` / `iFashuChuantou` / `iFashuKangxing` | ✅ |

**证据**：`ATTR-A1 战斗快照键 = map[iFashuChuantou:10 iWuliBaojiji:10]` —— 6 条心法升到 10 级，只有 10013/10019 进了战斗快照。

**影响**：玩家学「乾坤/刚毅/凌波/紫薇」这类**基础心法**，面板涨、战斗完全不涨；只有「器定/残月」这类**进阶心法**两边都涨。体验上就是「有些心法学了有用、有些没用」，与客户端提示文案表达的预期不符。

**修复建议**：与 A-1 同批处理；并在心法面板（1450）上区分「战斗生效 / 仅面板」，避免继续误导。

### A-3 【已确认】玩家的「命中」`iMingzhong` 是纯面板键

**位置**

- 面板写入：`entergame.go:286`（`{propIMingzhong, val(st.Attrs["iMingzhong"], 10)}`）
- 战斗侧：`fightflow.go:822` 只对**敌方**写 `iMingzhong`
- **玩家侧没有任何 `AttrOf(fid,"iMingzhong")` 读取方**（全仓 grep 仅命中面板、敌方 scope、`migrate.go:158` 导入）
- `embed/data/skills_data.json` 中 `#k(iMingzhong)` 引用 **0 次**

**影响**：面板显示的「命中」是**纯装饰**，战斗命中判定完全由五行（`iQiang*` / `iKang*`）决定。玩家堆命中属性不会有任何手感变化。

**修复建议**：若命中本就不该是战斗属性，则应从面板移除或明确标注「仅展示」；若应当生效，则需要补命中公式的读取方，并统一五行与命中的关系。

### A-4 【已确认】「防御」与「法术抗性」的通用减伤只对敌方生效

**位置**：`fighteffect.go:693-707`

```
// ②½ 玄关敌方防御/抗性减伤（设计 §8.4）：仅对登记为 UnitEnemy
// 且快照 Defence/Kangxing > 0 的敌人生效；玩家/灵兽/法宝目标完全不变，
// 普通遇敌/杀劫敌人快照为 0 时也不减伤。
if e.ctx.IsEnemyUnit(target) {
    if physical {
        if def, ok := e.ctx.AttrOf(target, "iDefence"); ok && def > 0 {
            dmg = dmg * 2000 / (2000 + int64(def))
        }
    } else if kang, ok := e.ctx.AttrOf(target, "iFashuKangxing"); ok && kang > 0 {
        dmg = dmg * 2000 / (2000 + int64(kang))
    }
}
```

**影响**

| 属性 | 面板 | 战斗 | 说明 |
|---|---|---|---|
| `iDefence` | ✅ | ⚠️ **仅作技能公式项**（`#k(iDefence)` 48 处），**通用减伤曲线对玩家不生效** | 玩家堆防御只有「技能公式里的那一项」生效 |
| `iFashuKangxing` | ✅ | ❌ **完全无减免**（`#k(iFashuKangxing)` 引用 0 次，且减伤分支被闸住） | 面板的法术抗性对玩家是 0 |
| `iWuliMianyi`（物理免疫） | ✅ | ✅ `fighteffect.go:721`（无闸） | 正常 |
| `iQuankang`（全抗） | 玩家无来源 | ✅ `fighteffect.go:745`（无闸） | 仅内丹能给灵兽 |
| `iWuliPofang`（破防） | ✅ | ✅ `fighteffect.go:726`（读施法方） | 正常 |

**影响范围**：玩家的「防御」和「法术抗性」两栏面板值，**在战斗里几乎不产生通用减免**；与之对照的「物理免疫」「破防」却是有效的 → 面板各栏的实际效力极不一致。

**修复建议**

1. 若设计确实只让敌方有通用减伤，则应在面板/说明中区分「敌方属性」，避免玩家误配；
2. 若玩家防御本该减伤，则把 `IsEnemyUnit` 闸改成「目标有非零防御/抗性快照即生效」，并补上玩家 `iDefence` 的基准抗性曲线；
3. 顺带核对 `iFashuKangxing` 对玩家是否应有任何消费方（当前是彻底的死键）。

### A-5 【已确认】「祭剑」等 5 个技能的物理暴击等级加成一笔未生效

> 🔴 **【第四轮审核：修复未生效，问题依然存在】**
> 上一轮的修复只改了 `skills_data.json` 的 `by_id.*.effects_detail`，而**运行时读的是 `by_group.*.effect_defs`**，
> 后者的 `attr` 至今仍是 `iPhysicalCrit`（死键）。`by_id.effects_detail` 在 Go 生产代码中**零读取方**。
> → **祭剑 1110301-1110305 的「物理暴击等级 +60/+120/+190/+280」至今仍然完全无效。**
> 完整证据与复现方式见 **§10.3**；根因（两份副本无守卫）见 **§10.4 / A-15**。

**位置**

- 数据：`embed/data/skills_data.json` 的 1110301-1110305，`effects_detail` 中：
```
{"type":"buff","state":"祭剑","turns":3,"attr":"iPhysicalCrit","value":280,
 "target":{"side":"self","selector":"single"},"layers_random":[1,2]}
```
- 战斗读取键：`fightcrit.go:44-58`（`critLevel`）
```
keys := []string{"iFashuBaoji"}
if physical {
    keys = []string{"iWuliBaojiji", "iWuliBaoji"}   // ← 权威键 + 旧键
}
```
- **`iPhysicalCrit` 在全部 Go 代码里零出现**（既无占位键，也无读取方）

**影响**

1. 技能描述写的「使用后为施法者增加**物理暴击等级**+60」（1110301）**完全无效**——加的键没人读；
2. **数值与描述也不一致**：1110301/1110302/1110303 的 desc 分别写 +60/+120/+190，而 JSON 里 `value` 统一是 280（1110304/1110305 的 +280 才对上）：
```
1110301 attr=iPhysicalCrit value=280 desc说+60
1110302 attr=iPhysicalCrit value=280 desc说+120
1110303 attr=iPhysicalCrit value=280 desc说+190
1110304 attr=iPhysicalCrit value=280 desc说+280
1110305 attr=iPhysicalCrit value=280 desc说+280
```
3. 连带说明 `fightcrit.go:9` 的注释「`iWuliBaoji` 物理暴击等级旧键：skills_data 里祭剑/狂怒等 stat_mod 仍在使用」**已经与数据脱节**——祭剑的 buff 实际写的是 `iPhysicalCrit`，不是 `iWuliBaoji`。

**修复建议**

- 把 1110301-1110305 的 `attr` 改为 `iWuliBaoji`（旧键，`fightcrit.go:49` 已兼容求和），或让 `critLevel` 兼容 `iPhysicalCrit`；
- 同步修正 value 与 desc 的数值差（60/120/190/280/280），或确认正确数值后回写 desc；
- 加一条数据守卫测试：`skills_data.json` 里出现的每个 `attr` 必须能在服务端找到消费方（这条守卫能一次性挡住同类死键）。

### A-6 【已确认】英雄内丹的属性既不在面板、也不进战斗

> **【核验修订：误报】** `-1` 是客户端 `summon_neidan_panel` 的 **20 格未装备内丹收纳区**（开格消耗、灵兽按境界开格；`info_neidan_item` desc 明确「共存于一只灵兽」），不是英雄属性槽。`NeidanBonus` 只认灵兽、`pushSummonInfo` 对 `-1` return 都是正确行为。本条不应作为缺陷。

**位置**

- 英雄内丹槽确实存在：`handlers/neidan.go:351-360`（`NeidanFreePos(st, heroNeidanOwnerID)`、`neidanNewSlot(st, typeID, heroNeidanOwnerID, pos)`），`heroNeidanOwnerID = -1`（`handlers/neidan.go:71`，与客户端 `summon_neidan_panel.lua.dec` 的 `hero_neidan_owner_id` 一致）
- 但 `NeidanBonus` **只认灵兽**：`neidan_attr.go:19-27` 遍历 `st.Summons` 找 `SummonID == summonID`，再按 `OwnerID == summonID` 匹配内丹 → 英雄内丹（OwnerID = -1）**永远匹配不到**
- 面板侧也不含内丹：`entergame.go:251-315`（`CharAttributes` 只合并装备与心法）
- 内丹变更也不刷新面板：`handlers/neidan.go:377-382`
```
func (h neidanHandler) pushSummonInfo(a *fs2server.PlayerActor, st *fs2server.PlayerState, summonID int32) {
    if summonID == heroNeidanOwnerID {
        return          // ← 英雄没有 406，直接跳过
    }
}
```

**影响**：玩家把内丹装到**英雄**身上 → 属性一点不加（战斗无）、面板也不显示（无 495 推送、`CharAttributes` 也不含内丹）。这是**完全静默**的功能缺失：客户端英雄内丹格能装、能卸，但没有任何数值反馈。

**修复建议**

1. 扩展 `NeidanBonus` 支持英雄（把 `OwnerID == heroNeidanOwnerID` 的内丹聚合到 `CharAttributes` 与战斗的叠加层）；
2. 若产品决定英雄内丹只做收藏/养成不做属性，则应在客户端明确提示，避免玩家以为已生效。


## 四、灵兽

### A-7 【已确认】灵兽面板的暴击字段漏掉内丹/stat_mod 增量

**位置**

- 406（`summon_payload.go:104-105`）——**裸值**：
```
// 暴击**等级**（客户端自行用 get_baoji_odds 换算率，不叠加）
"phy_baoji":   int32(s.PhyBaoji),
"magic_baoji": int32(s.MagicBaoji),
```
- 402（`handlers/summon.go:319-332`）——**只含 stat_mod，不含内丹**：
```
func summonElementMap(s *fs2server.SummonInstance) map[string]interface{} {
    var mods map[string]int64
    if s != nil {
        mods = fs2server.SummonPanelAttrs(s)     // ← 只有 stat_mod
    }
    return map[string]interface{}{
        "phy_baoji_rate":   fs2server.SummonPanelDelta(mods, "iWuliBaojidu"),
        …
    }
}
```
- 战斗侧：`fighttrigger.go:774-781` 内丹与 stat_mod **都**进 `SummonAttrMods`

**影响**

- 内丹给的**物理/法术暴击等级**：战斗中生效，406 面板看不到（面板显示的是裸 `s.PhyBaoji`）
- 内丹给的**暴击程度**：战斗中生效，402 面板看不到
- 与 A-12 的「同源」结论相比，这是灵兽链路上的**唯一两处例外**

**修复建议**：406 的 `phy_baoji`/`magic_baoji`、402 的 6 个字段统一用 `merged`（stat_mod + 内丹）取增量，与 `summon_payload.go:58-69` 已有的 `merged` 变量保持一致。

### A-8 【已确认】心法重置后不重发 495 面板

**位置**：`handlers/xinfa.go:315-332`

```
st.Xinfa.Levels = map[uint32]uint32{}          // :325 清空全部等级
…
hh.sendUpdateXinfa(st, a)                       // :331 只回心法熟练度/声望
SendSystemTip(a, hh.Cfg, "心法已重置，熟练度已返还。")
```

对比**学习**路径（`handlers/xinfa.go:265-269`）：

```
// 心法等级直接决定人物属性（XinfaAttrBonus → mergeXinfaAttrBonus
// → CharAttributes）。客户端人物属性面板只认 i_attribute 整表，
// 升级后不重发就会一直显示旧值（用户实证「心法学了但面板属性不涨」）。
sendEquipAttrs(a, st)                            // ← 重置路径缺这一行
```

**影响**：重置心法后，面板仍显示重置前的攻击/防御/五行/暴击值；直到下次登录或再次学习心法才被纠正。

**修复建议**：在 `handlers/xinfa.go:331` 后补 `sendEquipAttrs(a, st)`。

### A-9 【已确认】境界提升引起属性重算但不重发 495

> **【核验修订：误报】** 升级路径 `quest.go:346-353` 是 `Normalize()` 后立即 `BuildIAttribute(CharAttributes(st))`；登录路径 `login.go:1176 sendEnterGame` 内 `1190 Normalize()` → `1246 BuildIAttribute`。主路径都有 495，不 stale。

**位置**

- `state.go:754-756`：`if want := JingjieByLevel(st.Level); st.JIngjie != want { st.JIngjie = want }`
- `state.go:829-841`：`Normalize()` 内按等级档位补/重算 `iQiang*`（`qiangAttrKeys`）、`iFashuChuantou`、`iFashuKangxing`

这两处都在 `Normalize()` 内**静默改写 `st.Attrs`**，而 `Normalize()` 的调用点没有配套的 495 推送（495 的推送点在 `login.go:1223` / `quest.go:223` / `handlers/equip2.go:202` 等）。

**影响**：玩家升境界后，面板的强系/法穿/法抗要等到**下次登录或升级**才刷新。

**修复建议**：境界变更（`state.go:754`）后触发一次 495 重发，或把该重算移到专门的「属性变更」出口。

### A-10 【已确认】旧套装收集奖励的两个抗暴击键被静默丢弃

> **【核验修订：误报】** 当前 `equip_rules.json` 全文件 `iKangWuliBaojidu`/`iKangFashuBaojidu` **各 0 条**；`attrFields` 里只有 `iKangWuliBaoji`/`iKangFashuBaoji`（各 1 条）。`mergeAttrBonus` 的静默丢弃机制仍存在，日志/守卫建议可保留。

**位置**

- 数据：`embed/data/equip_rules.json` 的 `collect` 段里 `iKangWuliBaojidu` / `iKangFashuBaojidu` 各 18 条
- 打包时 `entergame.go:330-333`（`mergeAttrBonus`）对 `PropNameToID(name)` 失败的键**静默跳过**
- 而 `prop_rule.map_id2name`（`prop_rule.go:36-70`）**没有**这两个名字 → 全部丢弃
- 战斗白名单（`combat_rules.go:194-202`）也不含这两键

**影响**：这部分旧套装收集奖励**既不在面板显示、也不在战斗生效**，且没有任何日志或告警（`mergeAttrBonus` 静默 return）。与 A-5 的 `iPhysicalCrit` 是同一类问题：**数据里出现了服务端根本不认识的属性名**。

**修复建议**

1. 确认客户端 prop 表里这两个名字的权威键名（可能是 `iKangWuliBaojidu` 的另一种拼写），补进 `prop_rule` 或在 `mergeAttrBonus` 里做别名归一；
2. 在 `mergeAttrBonus` 丢弃分支加日志（属性名 + 玩家 uid），让这类问题**可观测**；
3. 与 A-5 一起加「数据属性名必须有消费方 / 必须能打包」的守卫测试。

### A-11 【已确认】内丹百分比加成的折算基数与 stat_mod 不同源

**位置**：`neidan_attr.go:36-51`

```
base := strings.TrimSuffix(k, "Pct")
var total int64
switch base {
case "iHpMax":
    total = int64(sum.MaxHP)      // ← 裸上限
case "iMpMax":
    total = int64(sum.MaxMP)      // ← 裸上限
default:
    continue
}
out[base] += total * v / 100
```

**机制**：内丹的「气血最大值 +17%」是按**裸 `s.MaxHP`** 折算成绝对值的；而同一只灵兽若还有 `stat_mod` 的 `iHpMax`（如神兽 910 圣血 +32106），两层叠加后：

- 面板上限 = 裸 MaxHP + 内丹(按裸算) + stat_mod
- 战斗权威上限 = 裸 MaxHP + 内丹(按裸算) + stat_mod（`hpMaxWithMods`）→ 两者一致 ✅
- 但**内丹标称的「百分比」对应的实际百分比已经变了**（分母被 stat_mod 抬高了），且 `applyPlan` 的钳制仍用裸上限（C-1）

**影响**：内丹百分比与 stat_mod 百分比是**两把不同的尺子**，叠乘关系与玩家/客户端理解的「百分比乘基础值」不一致。

**修复建议**：明确「内丹百分比以裸上限为基数」的口径并写进配置说明；或改为与 stat_mod 同源（按最终上限折算）。注意该改动会同时影响面板（`summon_payload.go:87`）与战斗（`hpMaxWithMods`），必须一起改。

### A-12 【正面结论】灵兽面板与战斗属性同源

**位置**：面板 `summon_payload.go:58-69` vs 战斗 `fighttrigger.go:774-781`

两者都用 `SummonPanelAttrs(s)`（stat_mod）+ `NeidanBonus(st, summonID)`（内丹），且战斗侧 `applyAttrMod`（`fighttrigger.go:667-681`）是**全键叠加**，不受玩家那条 10 键白名单约束。

**结论**：灵兽是三类单位里属性链最干净的一类。唯一的例外是 A-7 的两个暴击字段。修复 A-7 后，灵兽可作为「面板/战斗同源」的参考实现，**反过来用来改玩家侧**。

### A-13 【边界结论】敌方没有属性面板对应物

> **【核验修订】** `fight_prop_wnd` 只有 `hero_prop_mapping_rule` 与 `summon_prop_mapping_rule` 两套属性映射；fabao 只有 `set_fabao` 按钮/图片/等级，没有属性表。敌方无面板成立，但原文「hero/summon/fabao」括注不准确。

**证据**（客户端只读核对）

- 客户端 `E:\封神2\_offline\exported\game\fight\` 共 83 个 `*.lua.dec`；其中含 `iAttack` 的只有 `ui/fight_skill_wnd.lua.dec` 与 `ui2/fight_skill_wnd.lua.dec`，且那 3 处只是**「技能名 → 属性名」字典**（:24 致命 / :36 定远 / :38 雷翼），不是属性面板
- 数值属性面板 `fight_prop_wnd.lua.dec` 的绑定为 hero/summon/fabao 三类，**无敌方**
- 右键敌人弹出的 `fighter_info_wnd.lua.dec` 只显示**名字 + 增益/减益图标**

**结论**：敌方的属性加成**没有面板对应物**，因此不存在「面板 vs 战斗」错位；敌方属性只在服务端战斗内部使用（`enemyAttrs` → `enemySkillScope`）。

### A-14 【提示】敌方 `iMingzhong` 是死键

**位置**：`fightflow.go:670` 写入 `m["iMingzhong"] = uint64(e.Mingzhong)`，但全仓无任何读取方。

**影响**：敌方快照里的「命中」配置项不参与任何计算（与 A-3 的玩家侧同源问题）。

## 五、属性键 × 面板/战斗 交叉表

图例：**P** = 面板有；**B** = 战斗有真实消费方；**~B** = 在战斗 scope 内但无任何公式/闸读取（present but unused）；**✗** = 无。

### 玩家

| 属性键 | 面板 | 战斗 | 备注 |
|---|---|---|---|
| `iAttack` | ✅ | ✅（仅基础值） | 装备/心法加成部分 **✗**（A-1） |
| `iDefence` | ✅ | ⚠️ 仅公式项 | 通用减伤曲线对玩家不生效（A-4） |
| `iSpeed` | ✅ | ✅（仅基础值） | 装备/心法加成部分 **✗**（A-1） |
| `iMingzhong` | ✅ | **✗** | 纯面板键（A-3） |
| `iHp` / `iMp` | ✅ | ✅ | 走字段不走来 scope |
| `iHpMax` / `iMpMax` | ✅ | ⚠️ 仅基础值 **【核验修订：C-8 后已进战斗上限】** | 装备/心法加成部分 **✗**（A-1 / C-8） |
| `iQiang*` / `iKang*` | ✅ | ✅（仅基础值） | 装备/心法加成部分 **✗**（A-1） |
| `iFashuChuantou` | ✅ | ✅ | 法穿公式有大量引用 |
| `iFashuKangxing` | ✅ | **~B** | 唯一消费方被 `IsEnemyUnit` 闸住（A-4） |
| `iWuliBaojiji` / `iFashuBaoji` | ✅ | ✅ | `critLevel` |
| `iWuliBaojidu` / `iFashuBaojidu` | ✅ | ✅ | `baojiDegreePct` |
| `iKangWuliBaoji` / `iKangFashuBaoji` | ✅（仅装备提供时） | ✅ | `fighteffect.go:670/672` |
| `iWuliPofang` / `iWuliMianyi` | ✅ | ✅ | `fighteffect.go:726/721` |
| `iAbility` | ✅ | **✗** | 战斗不用；但排行榜用（`ranking.go:141`），属展示/排名键 |
| `iExp`/`iCash`/`iExpNext`/`iSchool`/`iGrade`/`iJingjie` | ✅ | 部分 | `iGrade`/`iJingjie` 参与破防免疫换算 |

### 灵兽

| 属性键 | 面板 | 战斗 | 备注 |
|---|---|---|---|
| `iAttack`/`iDefence`/`iSpeed` | ✅ 406 | ✅ | 口径一致 |
| `iHpMax`/`iMpMax`/`iHp`/`iMp` | ✅ 406 | ✅ | 上限一致，**血量钳制不一致**（C-1） |
| `iQiang*` / `iKang*` | ✅ 406 | ✅ | 口径一致 |
| `iWuliBaojiji` / `iFashuBaoji` | ⚠️ 406 只发裸值 | ✅ | 内丹/stat_mod 增量未进面板（A-7） |
| `iWuliBaoji`（旧键） | ✗ | ✅ | `fightflow.go:504` 占位 0，stat_mod 叠加 |
| `iWuliBaojidu` / `iFashuBaojidu` | ⚠️ 402 只含 stat_mod | ✅ | 内丹增量未进面板（A-7） |
| `iWuliPofang`/`iWuliMianyi`/`iFashuChuantou`/`iFashuKangxing` | ✅ 402 | ✅（法抗对玩家/灵兽无效） | A-4 |
| `iKangWuliBaoji` / `iKangFashuBaoji` | **✗** 402/406 无字段 | ✅ | 内丹可给（各 48 次），战斗生效但面板无 |
| `iQuankang` | **✗** | ✅ | 内丹可给（48 次），`fighteffect.go:745` 生效 |
| `iHealInPct` | **✗** | ✅ | stat_mod 10 处，`fighteffect.go:1465` 生效；`prop_rule` 无此名 |

### 敌方

| 属性键 | 面板 | 战斗 | 备注 |
|---|---|---|---|
| `iSpeed` | ✗ | ✅ | `enemyAttrs` `fightflow.go:661`（站位号） |
| `iAttack` / `iDefence` | ✗ | ✅ | 配置快照 → `fightflow.go:664-668` |
| `iQiang*` / `iKang*` | ✗ | ✅ | 配置快照 |
| `iFashuChuantou` / `iFashuKangxing` | ✗ | ✅ | 抗性对玩家/灵兽无效、对敌方有效（A-4） |
| `iGrade` / `iJingjie` / `iHpMax` / `iHp` | ✗ | ✅ | `enemySkillScope` `fightflow.go:752-757` |
| `iWuliBaojiji` / `iFashuBaoji` | ✗ | ✅ | `combat_rules.crit.enemyLevel` |
| `iMingzhong` | ✗ | **~B** | 死键（A-14） |

### 技能 / 状态加成

| 通道 | 属性键 | 面板 | 战斗 |
|---|---|---|---|
| `stat_mod`（灵兽被动，8 键） | `iAttack` `iFashuBaoji` `iHealInPct` `iQiangdi` `iQiangfeng` `iQianghuo` `iQiangshui` `iWuliBaoji` | ✅ 406 | ✅ |
| `buff`（状态，8 键） | `iAttack` `iHpMax` `iPhysicalCrit` `iQiangdi` `iQiangfeng` `iQianghuo` `iQiangshui` `iSpeed` | ✗（战斗内临时态，面板不显示是合理的） | ✅ 6 键；**`iPhysicalCrit` ✗ 死键**（A-5） |
| 敌方状态 | 玄关配置 | ✗ | ✅ |
| `fight_status.json` | **0 个属性键**（只有 icon/name/prop/effect_list，`prop` 值仅 增益/减益/被动/空） | — | — |

## 六、面板刷新覆盖

> 口径更正：玩家属性主帧是 **495**（`BuildIAttribute`，`entergame.go:226-234`），**497** 是技能列表（`BuildSkillList`）。灵兽属性主帧是 **406**（`rpc_client_summon_info`），另有 **402**（`rpc_client_summon_element`，`handlers/summon.go:46`）。

**会刷新 495（玩家面板）**

| 触发 | 位置 |
|---|---|
| 登录 | `login.go:1223` |
| 升级 | `quest.go:223` |
| 穿/脱装备、切装备组 | `handlers/equip2.go:202`（发送器）→ `:276` / `:435` / `:519` |
| 强化 / 镶金 / 升阶 / 镶宝石 / 摘宝石 | `handlers/equip_growth.go:195/295/364/492/533` |
| 旧装备强化/熔炼 | `handlers/equip_legacy.go:292/781/850` |
| 出售装备 | `handlers/bag.go:515` |
| NPC 商店 | `handlers/npc_shop.go:68` |
| 家园加速 | `handlers/home.go:483` |
| **心法升级（1456）** | `handlers/xinfa.go:269` |
| 玄关 | `handlers/xuanguan.go:400`（只发单个键） |

**不会刷新 495**

| 变更 | 位置 | 对应问题 |
|---|---|---|
| **心法重置（1457）清空全部等级** | `handlers/xinfa.go:325`（之后只有 `sendUpdateXinfa` + 系统提示） | **A-8** |
| **境界提升引起强系/法穿重算** | `state.go:754-756`、`state.go:829-841` | **A-9** |
| 英雄内丹装备/卸下/升级/炼化/取回 | `handlers/neidan.go:743/744/826/904/899-906` | **A-6**（**【核验修订：误报】** `-1` 是收纳区，不是英雄属性槽，刷新无意义） |

**会刷新 406（灵兽面板）**：`login.go:996`、`handlers/summon.go:1340`、`handlers/summon.go` 各变更（548/588/733/748/881/1051/1090/1191）、`summon_growth.go:280`、`handlers/item_use_effect.go:112/130`、内丹 `handlers/neidan.go:678/679` / `713/714` / `906` / `944`

**不会刷新 406**

| 变更 | 位置 | 对应问题 |
|---|---|---|
| **内丹装到英雄（owner=-1）** | `handlers/neidan.go:380` 直接 return | **A-6** |
| **内丹炼化（1537）产出/升级** | `handlers/neidan.go:719-745`（只有 1537/1527 帧，无 `pushSummonInfo`） | **【核验修订：不成立】** 1537 的 `neidanProduceHero` 产出到收纳区 `heroNeidanOwnerID`，不改变已装备灵兽的内丹；714-716 的拖拽装备/卸下路径有 `pushSummonInfo` |

## 七、三类区分

### 已确认问题

> **【第四轮审核更新】** 本表已按当前代码基线复核：A-1/A-2/A-7/A-8 标记为**已修复**，
> A-5 标记为**修复未生效**，新增 A-15 与「玩家 `iGrade` 缺失」。详见 §十。

| 编号 | 确认依据 | 证据形式 | 第四轮状态 |
|---|---|---|---|
| **A-1** | 战斗快照只保留 10 键白名单 | 临时测试输出：`面板 iAttack=110 / 战斗 100`、`战斗快照 = map[]` | ✅ **已修复**（交叉表零错位） |
| **A-2** | 心法 21 条映射 vs 10 键白名单 | 临时测试输出：`战斗快照键 = map[iFashuChuantou:10 iWuliBaojiji:10]` | ✅ **已修复** |
| **A-3** | `#k(iMingzhong)` 引用 0 次 + 无 `AttrOf` 读取方 | 全仓 grep + JSON 计数 | ✅ 仍属实，未修 |
| **A-4** | `IsEnemyUnit` 闸 + 注释明写「玩家/灵兽/法宝目标完全不变」 | 源码逐行复核（`fighteffect.go:696`） | ✅ 仍属实，未修 |
| **A-5** | `iPhysicalCrit` 全仓零命中 | 全仓 grep + 数据逐条枚举 | ❌ **修复未生效**（改错了数据副本，见 §10.3） |
| **A-6** | **【核验修订：误报】** `-1` 是内丹收纳区，不是英雄槽 | 客户端 `summon_neidan_panel` + `info_neidan_item` | ✔️ 误报（命名已澄清） |
| **A-7** | 406/402 取值处无 `merged` | 源码逐行复核 | ✅ **已修复** |
| **A-8** | 重置路径无 `sendEquipAttrs` | 源码逐行复核（与学习路径 `:269` 对照） | ✅ **已修复**（`handlers/xinfa.go:334`） |
| **A-9** | **【核验修订：误报】** 升级/登录主路径 `Normalize()` 后都发 495 | `quest.go:401`、`login.go:1302` | ✔️ 误报 |
| **A-10** | **【核验修订：误报】** 当前配置两键各 0 条；静默丢弃机制存在 | Python 解析 `equip_rules.json` | ✔️ 误报（已加日志） |
| **A-11** | 内丹百分比基数取裸值 | 源码逐行复核（`neidan_attr.go:40-52`） | ✅ 仍属实，未修 |
| **A-12** | 面板/战斗同源 | 源码逐行复核 | ✅ 属实（A-7 修复后已无例外） |
| **A-13** | **【核验修订】** `fight_prop_wnd` 只有 hero/summon 两套属性映射 | 客户端 `fight_prop_wnd.lua.dec:3/80/195-206/457-471` | ✅ 部分属实 |
| **A-14** | 敌方 `iMingzhong` 无读取方 | 全仓 grep（`fightflow.go:822`） | ✅ 仍属实，未修 |
| **A-15** | 🆕 两份技能数据副本无全量守卫 | `xk_131_test.go:1367` 仅覆盖 4 个 131 组 | 🆕 **新增（严重）** |
| **§10.6** | 🆕 玩家 `st.Attrs` 不含 `iGrade` → 受击方减伤率偏差 | `fighteffect.go:723/746` + `quest.go:320-323`；实测偏差 6.25x | 🆕 **新增** |

### 疑似问题（需真机 / 客户端 / 产品确认）

| 编号 | 待验证的点 | 建议验证方式 |
|---|---|---|
| **A-4（数值影响量）** | 玩家堆防御/法抗的**实际收益**（技能公式里 `#k(iDefence)` 的 48 处引用各自贡献多少） | 逐技能核算，或真机 A/B 对比 |
| **A-6（口径归属）** | 英雄内丹**是否应当**提供属性 | 需产品决策（客户端已有英雄内丹格） |
| **A-5（数值）** | 祭剑正确的暴击等级应是 60/120/190/280/280 还是统一 280 | 需对照客户端原表/真机 |
| **A-9** | 境界提升后面板强系/法穿的实际陈旧时长 | 真机升境界后立刻看面板 |
| **A-10** | `iKangWuliBaojidu`/`iKangFashuBaojidu` 的权威 prop 名 | 查客户端 prop_rule 源表 |
| **A-11** | 内丹百分比是否应与 stat_mod 同基数 | 需产品/数值口径确认 |

### 未发现问题但值得注意的点

1. **灵兽是全项目最干净的属性链**（A-12）：面板与战斗同源、全键叠加，可以作为玩家侧改造的参考实现。
2. **敌方没有属性面板**（A-13）：因此不存在面板/战斗错位；敌方属性只在战斗内部使用。
3. **灵兽的内丹确实在面板上、也确实在战斗里生效**（A-6 的反面）：`summon_payload.go:59` 与 `fighttrigger.go:774` 同源，用户点名的「灵兽内丹属性」这条**是通的**——只有英雄内丹不通。
4. **心法/装备的暴击类加成（10 键白名单）是通的**：面板有、战斗也读（`fightcrit.go:46-58`、`fighteffect.go:670/674/721/726`），这部分设计正确。
5. **状态类（`buff`）加成在战斗里生效但不进面板**——这是**正确**的：战斗内临时状态本就不该写进角色面板。唯一例外是 `iPhysicalCrit`（A-5）。
6. **`fight_status.json` 不含任何属性键**（只有 icon/name/prop/effect_list），所以状态表不是属性加成的来源，加成一律走 `skills_data.json` 的 effect_defs 与状态层。
7. **`iAbility` 战斗不用但排行榜用**（`ranking.go:141`），属展示/排名键，不算缺陷。
8. **灵兽侧有 4 个键只进战斗不进面板**（`iKangWuliBaoji`/`iKangFashuBaoji`/`iQuankang`/`iHealInPct`）——内丹与 stat_mod 确实给了这些加成且战斗生效，但 402/406 没有对应栏位，玩家看不到。属于「可展示性缺失」而非「生效缺失」，影响小于 A-1。

## 八、修复优先级

| 顺序 | 问题 | 理由 |
|---|---|---|
| 1 | **A-1 + A-2**（玩家装备/心法不进战斗） | 影响面最大：13 个键、4 类单位装备、12 条心法；且直接决定战斗数值 |
| 2 | **A-5**（数据里的死属性名） | 数据有、服务端不认，静默失败；修完加守卫测试可永久堵住同类。**【核验修订】** A-10 为误报，移出 |
| 3 | **A-6**（英雄内丹无效） | **【核验修订：误报】** `-1` 是内丹收纳区，本就不应给英雄加属性，移出 |
| 4 | **A-3 + A-4 + A-14**（死键 / 闸住的效果） | 需要产品口径确认，但一旦确认改起来都很小 |
| 5 | **A-7 + A-8 + A-9**（面板漏字段 / 面板不刷新） | 纯展示层，改动小、风险低 |
| 6 | **A-11** | 需数值口径确认，且要面板与战斗同批改 |
| 7 | **A-12 / A-13** | 正面结论，无需改动 |

> **【核验修订】** A-6、A-10 应移出修复队列（误报）；A-9 改为「加回归测试，不改代码」；A-5 保留；A-1/A-2 已修复。

**建议的收敛方向**：以灵兽链路（A-12）为模板，把玩家的属性来源也收敛成「**面板层 = 战斗层 = 同一份合并结果**」：

1. 抽一个 `PlayerBattleAttrs(st)`：返回 `st.Attrs` + 装备加成 + 心法加成（与 `CharAttributes` 同源）；
2. 面板与战斗都消费它，面板只再减去「纯展示字段」；
3. 血蓝上限走《战斗 RPC 推送与头顶 HP/MP 显示审核报告》§4 的 `BattleHPMax/BattleMPMax` 单一真值源；
4. 加一条**数据守卫测试**：`skills_data.json` / `equip_rules.json` / `info_neidan_tips.lua.dec` 里出现的每个属性名，必须能被打包（`PropNameToID` 成功）**且**在服务端有消费方。

---

## 九、审查方法

### 9.1 查看过的文件与范围

**服务端核心（`E:\封神2\fs2_server`）**

| 主题 | 文件与位置 |
|---|---|
| 玩家面板装配 | `entergame.go:226-315`（`BuildIAttribute` pid=495、`CharAttributes`、`mergeEquipAttrBonus`/`mergeXinfaAttrBonus`/`mergeAttrBonus`） |
| 战斗属性快照 | `combat_rules.go:151-212`（`battleCritAttrKeys`/`combatCritPropNames`/`BattleCritEquipAttrs`） |
| 战斗取值路径 | `fightflow.go:1043-1072`（`baseAttrs`）、`fightflow.go:1016-1040`（`Attrs`）、`fightturn.go:640-672`（`AttrOf`） |
| 装备加成 | `equip2_attr.go:13-66`（`EquipAttrBonus`/`EquipCollectBonus`）、`embed/data/equip_rules.json`（`attrFields`/`collect`） |
| 心法加成 | `xinfa_config.go:22-301`（`XinfaDef` 20 条 + `XinfaAttrBonus` 21 条映射）、`handlers/xinfa.go` |
| 内丹加成 | `neidan_attr.go:15-57`（`NeidanBonus`）、`neidan_config.go`（属性中文名→key 映射）、`embed/info/info_neidan_tips.lua.dec`、`embed/data/data_prop_rule.lua.dec` |
| 灵兽属性 | `summon_payload.go:37-118`（406 装配）、`fighttrigger.go:686-823`（`collectSummonStatMods`/`registerSummonStatMods`/`SummonPanelAttrs`）、`fightflow.go:476-518`（`summonAttrs`） |
| 敌方属性 | `fightflow.go:655-760`（`enemyAttrs`/`enemySkillScope`）、`xuanguan_enemy.go`（配置→`FightEnemy` 快照） |
| 技能属性加成 | `embed/data/skills_data.json`（`by_id.*.effects_detail` 的 `stat_mod` / `buff`）、`fightcrit.go`、`fightplan.go:907-945`（`StateAttrMods`）、`fighteffect.go:2895-2990`（状态属性写入） |
| 减伤与命中公式 | `fighteffect.go:660-760`、`fighteffect.go:429-446`、`fighteffect.go:1462-1466` |
| 面板推送 | `login.go:996/1223`、`quest.go:223`、`handlers/equip2.go:198-204`、`handlers/equip_growth.go`、`handlers/equip_legacy.go`、`handlers/xinfa.go:269`、`handlers/neidan.go:377-388`、`handlers/summon.go:319-332`、`summon_growth.go:280` |

**客户端侧（只读，仅作属性面板佐证）**

- `E:\封神2\_offline\exported\game\fight\`（83 个 `*.lua.dec`）：含 `iAttack` 的只有 `ui/fight_skill_wnd.lua.dec`、`ui2/fight_skill_wnd.lua.dec`（且只是技能名→属性名字典）；数值属性面板为 `fight_prop_wnd.lua.dec`（hero/summon/fabao）；`fighter_info_wnd.lua.dec` 只显示名字与状态图标
- `E:\封神2\_offline\exported\game\fight\scene\fighter.lua.dec:125-134`（属性监听白名单）

### 9.2 运行过的命令及结果摘要

| 命令 | 结果 |
|---|---|
| `go vet ./...` / `go vet .` | **退出码 0，无告警**（专项期间另一次因并发会话的半成品 `migrate.go` / `quest.go` 短暂失败，非本专项引入；并发会话完成前该目录可能处于编译不通过状态） |
| `go test . -run 'TestAttrAudit' -v` | 4 个验证测试全部 PASS，打印对照行：<br>`ATTR-A1 面板 iAttack = 110 / iDefence = 60 / iSpeed = 30 / iHpMax = 10 / iMpMax = 10`<br>`ATTR-A1 战斗快照键 = map[iFashuChuantou:10 iWuliBaojiji:10]`（iAttack/iDefence/iSpeed/iHpMax/iMpMax **均不含**）<br>`ATTR-A2 战斗 iAttack = 100, iDefence = 50` vs `面板 iAttack = 110, iDefence = 60`<br>`ATTR-A4 EquipCollectBonus = map[iAttack:25]` / `面板 iAttack = 125` / `战斗快照 = map[]`（空）<br>`ATTR-A3 内丹 type=1001 lv=1 → map[iHpMax:366]` / `面板 maxhp = 10366` |
| `go test .`（根包） | **ok fs2server**（专项临时测试清理后；含临时测试文件时会因第 1 部分刻意失败的断言而 FAIL，与本专项无关）。**【核验修订】** 无法回溯文档时点；核验时当前工作区全量仅剩并发新增 escort 两个用例失败（单独跑 PASS） |
| PowerShell + `ConvertFrom-Json` 遍历 `skills_data.json` | `stat_mod` 8 键（iAttack / iFashuBaoji / iHealInPct / iQiang×4 / iWuliBaoji）、`buff` 8 键（iAttack / iHpMax / iPhysicalCrit / iQiang×4 / iSpeed）；`iPhysicalCrit` 仅出现在 1110301-1110305 的祭剑 buff |
| 正则提取 `info_neidan_tips.lua.dec` | 528 条 grade 属性文案，去重后 17 个中文属性名 → 经 `neidanAttrAlias` + `prop_to_name` 映射为 19 个服务端键（含 1 个 `*Pct`） |
| `equip_rules.json` 解析 | `attrFields` **23 键**（原写 22，核验修订）；`collect.rewardKeyMap` 3 键；`collect.newSets` 3 套；旧套装里 `iKangWuliBaojidu`/`iKangFashuBaojidu` **各 0 条**（原写各 18 条，核验修订） |
| 全仓 grep（`iPhysicalCrit` / `iMingzhong` / `iAbility` / `#k(iDefence)` / `#k(iFashuKangxing)` / `#k(iMingzhong)`） | `iPhysicalCrit` **0 命中**（死键）；`#k(iDefence)` 48 处；`#k(iFashuKangxing)` **0 处**；`#k(iMingzhong)` **0 处**；`iAbility` 仅面板 + 排行榜 |
| `git status --porcelain` | 交付前与基线快照逐行 diff：**本专项新增的临时文件已全部删除**，未改动任何已跟踪产品代码（仅新增 `docs/attr_bonus_panel_vs_battle_audit.md`） |

### 9.3 临时验证文件与清理

- 临时文件：`E:\封神2\fs2_server\zz_tmp_attr_audit_internal_test.go`（包 `fs2server`，约 6 KB，文件名带 `zz_tmp_` 前缀便于识别；文件头注释已标注「TEMPORARY AUDIT VERIFICATION FILE … MUST be deleted before delivery」）
- 内含 4 个验证测试：

| 测试 | 作用 | 断言性质 |
|---|---|---|
| `TestAttrAudit_XinfaPanelVsBattle` | 心法 6 条（10001/10006/10011/10012/10013/10019）的面板值 vs 战斗快照键集 | PASS（打印对照） |
| `TestAttrAudit_BattleScopeVsPanel` | 走真实取值路径 `fs.Attrs(fid)` 比对面板 `CharAttributes` | PASS（打印对照） |
| `TestAttrAudit_EquipBonusPanelVsBattle` | 装备套装收集奖励（`EquipCollectBonus`）的 iAttack 面板 vs 战斗快照 | PASS（打印对照） |
| `TestAttrAudit_SummonNeidanPanelVsBattle` | 内丹 iHpMax 折算 + 灵兽面板 maxhp | PASS（打印对照） |

辅助函数 `AttrAuditPanelValue(t, st, name)` 按属性名从 `CharAttributes` 输出里取值。**该文件已在交付前删除**；复现方式见 §七「证据形式」列与 §三 各条的代码片段。

### 9.4 方法说明

1. **两条链路各自测绘**：先分别画出「面板装配链」与「战斗取值链」的完整调用路径，再逐键比对——不做任何「凭经验认为应该生效」的假设。
2. **口径交叉比对**：把每个属性键的**面板来源**（存档字段 / 装备 / 心法 / 内丹 / 技能 stat_mod / 状态 buff）与**战斗消费方**（`AttrOf` 读取点 / 公式 `#k()` 引用 / 减伤闸 / 钳制函数）列成一张表，逐格判定 P / B / present-but-unused。
3. **「有值 ≠ 生效」专项核查**：对每个能产出属性的键，确认服务端**存在读取方**；无读取方的一律记为「死键」（A-3、A-5、A-10、A-14）。对每个消费方，确认它**不被条件闸挡住**（A-4 的 `IsEnemyUnit` 闸）。
4. **子代理并行取证**：派 1 个只读子代理做属性键全量交叉表（枚举 5 类来源的键集 + 逐键判定 + 面板刷新点普查），其结论**逐条回原文复核行号后才采信**；本报告每条位置引用均已亲自复核。
5. **临时测试验证**：对可运行时验证的结论编写内部测试，用**可执行输出**作为证据，而非静态推理。
6. **工作区清洁**：以进入时的 `git status --porcelain` 快照为基线，逐行 diff 校验交付后无残留。

---

## 十、第四轮审核结论（2026-12-09，按当前代码基线实测复核）

> **本节是第四轮审核的最终结论，覆盖第三轮「核验修订」中的一切判定。**
> 审核基线：A-1/A-2 已修复后的当前工作区（`combat_rules.go` 已有 `BattleEquipAttrs`）。
> 方法：① 逐条回源码复核；② 写临时内部测试，用**可执行输出**做证据（测试已删除）；
> ③ 对每个属性键生成「面板 495 值 vs 战斗 scope 值」全键交叉表。
> 完整证据：`docs/attr_bonus_panel_vs_battle_audit_verification_round4.md`。

### 10.1 逐条判定（覆盖前几轮）

| 编号 | 第四轮判定 | 一句话 |
|---|---|---|
| **A-1** | ✅ **已修复（实测确认）** | 全部战斗属性键面板==战斗；交叉表 26 键零错位 |
| **A-2** | ✅ **已修复（实测确认）** | 心法 6 条（10001/10006/10011/10012/10013/10019）在面板与战斗完全一致 |
| **A-3** | ✅ 属实（仍未修） | `iMingzhong` 仍无任何战斗消费方 |
| **A-4** | ✅ 属实（仍未修） | `IsEnemyUnit` 闸仍在 `fighteffect.go:696` |
| **A-5** | ❌ **「已修复」不成立 —— 修复未生效（严重）** | 运行时读的 `by_group` 仍是 `iPhysicalCrit` 死键 |
| **A-6** | ✔️ 误报（维持） | `-1` 是内丹收纳区，命名已澄清为 `NeidanStorageOwnerID` |
| **A-7** | ✅ 已修复（实测确认） | 406/402 已叠加 `merged`（stat_mod + 内丹） |
| **A-8** | ✅ 已修复（实测确认） | `handlers/xinfa.go:334` 已补 `sendEquipAttrs` |
| **A-9** | ✔️ 误报（维持） | 升级/登录主路径 `Normalize()` 后都发 495 |
| **A-10** | ✔️ 误报（维持） | 当前配置两键各 0 条；静默丢弃机制已加日志 |
| **A-11** | ✅ 属实（仍未修） | 内丹百分比仍按裸 `MaxHP/MaxMP` 折算 |
| **A-12** | ✅ 属实 | 灵兽面板与战斗同源（A-7 修复后已无例外） |
| **A-13** | ✅ 部分属实（维持） | 敌方无面板成立；fabao 仅按钮/等级，无属性表 |
| **A-14** | ✅ 属实（仍未修） | 敌方 `iMingzhong` 仍无读取方 |
| **A-15** | 🆕 **新增（严重）** | `skills_data.json` 两份副本无全量守卫，漂移已实际发生（A-5 即其后果） |

**统计**：已修复 5（A-1/A-2/A-7/A-8 + A-5 的**部分**修复）、仍属实 6（A-3/A-4/A-11/A-12/A-13/A-14）、误报 3（A-6/A-9/A-10）、**修复未生效 1（A-5）**、新增 1（A-15）。

### 10.2 A-1 / A-2 修复的实测确认

**证据**（临时测试，真实建号基线 `LevelAttrs(60)` + 6 条心法 10 级 + 完整开战装配）：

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

**结论**：原 A-1 声称的「13 键面板涨、战斗不涨」已**不复存在**。剩余的 DIFF 项全部是**非战斗属性**（`iAbility` 排行榜用、`iCash/iExp/iExpNext/iHp/iMp/iSchool/iGrade/iJingjie` 走独立字段路径），不构成面板/战斗错位。

> ⚠️ **方法论提示（复现者必读）**：构造测试态时若用 `st.Attrs = map[string]uint64{}` 空表，
> 会让 `iSpeed`/`iMingzhong` 等键「面板有值、战斗无值」的**假 DIFF** 出现——
> 因为面板侧 `val(v, 10)` 有兜底默认值，而战斗侧 `st.Attrs` 缺键时 `AttrOf` 返回 `ok=false`。
> 真实存档由建号路径 `LevelAttrs(60)`（`newuid.go:55`）写入全套 `levelGrowAttrKeys`，
> **不会缺键**。同理，若给玩家分配了与灵兽 `SummonID` 相同的 fighterID，
> `summonByID` 会抢先命中（`findSummon` 有 uid 升序兜底），属性表会被整张换成灵兽的
> ——本轮曾因此观测到假象「玩家 `iGrade=1`」，实为灵兽等级。

### 10.3 ❌ A-5：修复未生效（本次审核的核心发现）

**上一轮改了什么**：`skills_data.json` 的 `by_id.1110301..1110305.effects_detail`，
`attr` 由 `iPhysicalCrit` 改为 `iWuliBaoji`，`value` 改为 60/120/190/280/280。

**运行时实际读什么**：`skills_data.go:94` 的 `EffectDefsOf(skillID)` → `GroupOf(skillID)`
→ `ByGroup[skillID[:6]]`（即 `by_group.111030`）。注释明写：

```
// EffectDefs 结构化效果声明（M5.1 合并，仅 by_group 审核组有）：
// by_id 条目无此字段（经 ByGroup[id[:6]] 查组级声明，防两份数据漂移）。
```

**关键**：`by_id` 的 `effects_detail` 字段在 Go 生产代码里**没有任何读取方**
（全仓 grep 仅命中 `xk_131_test.go` 与 `attr_panel_battle_parity_internal_test.go` 两个**测试**文件）。
上一轮改的是**测试读的那一份**，运行时读的那一份没动。

**当前两份数据的状态**：

```
by_group.111030.effect_defs  buff: {'attr': 'iPhysicalCrit', 'value_by_grade': [60,120,190,280,280]}   ← 运行时用这份
by_id.1110301.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 60}                              ← 测试读这份
by_id.1110302.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 120}
by_id.1110303.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 190}
by_id.1110304.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 280}
by_id.1110305.effects_detail buff: {'attr': 'iWuliBaoji',    'value': 280}
```

**端到端实证**：

```
A5-RUNTIME 1110301 group-effect_defs buff attr="iPhysicalCrit" value_by_grade=[60 120 190 280 280]
A5-RUNTIME 1110305 group-effect_defs buff attr="iPhysicalCrit" value_by_grade=[60 120 190 280 280]
A5-E2E 运行时 buff 写入键 = "iPhysicalCrit"
A5-E2E *** 死键确认：写入 "iPhysicalCrit"，但 critLevel 只读 iWuliBaojiji/iWuliBaoji → 加成无效
```

**结论**：**祭剑 1110301-1110305 的「物理暴击等级 +60/+120/+190/+280」至今完全无效**。
- 写入侧：`fighteffect.go:2997-3005` 按 `p["attr"]` 原样写进状态 `Attrs`；
- 读取侧：`fightcrit.go:49` 物理轨只读 `iWuliBaojiji` + `iWuliBaoji`；
- `iPhysicalCrit` 在全部 Go 代码里**零命中**（含 `StateAttrMods` 只做同键累加，不做键名转换）。

> 即：状态层确实挂上了「物理暴击等级」这个增益，客户端也可能画出增益图标，
> 但暴击率计算读不到它 —— **玩家看到的是「加了暴击」，实际暴击率没变**。

**修复建议**（本次审核不实施，仅记录）：

1. 改 `by_group.111030.effect_defs[1].attr` 为 `iWuliBaoji`（与 `by_id` 已改的值一致）；
2. **同时**决定 `by_id.effects_detail` 是否保留（它是给测试/审计读的镜像，两份应保持同源）；
3. 加一条**全量**守卫测试：`skills_data.json` 里每个 `by_group.*.effect_defs[*].attr`
   必须在服务端有消费方，且与对应 `by_id.*.effects_detail[*]` 同名字段一致（见 A-15）。

### 10.4 🆕 A-15：`skills_data.json` 两份副本缺少全量守卫（严重）

**性质**：A-5 的根因。A-5 之所以能「改了但没生效」而不被发现，正是因为缺少全量守卫。

**现状**：

| 守卫 | 覆盖范围 | 能否发现祭剑漂移 |
|---|---|---|
| `xk_131_test.go:1367` `jl131EffectKeyFields` 比对 | **仅 4 个组**：`131040`/`131080`/`131090`/`131100` | ❌ 不能 |
| `attr_panel_battle_parity_internal_test.go` | 只比对 1110301-1110305 的 `by_id.effects_detail` 是否含 `iWuliBaoji` | ❌ 不能（只读 by_id，且方向相反） |
| 全量「每个 attr 都有消费方」守卫 | **不存在** | ❌ 不能 |

**风险**：任何技能组只要改了 `by_id` 而没改 `by_group`（或反之），就会出现
「测试通过、真机不生效」的静默失败，且**不会被任何测试发现**。

**建议**：新增守卫测试，断言
① 每个 `by_group.*.effect_defs[*].attr` 能在 Go 侧找到消费方（或在显式白名单里）；
② 对每个组，`by_id.*.effects_detail[i]` 与 `by_group.<组>.effect_defs[i]` 的
`type`/`attr`/`state`/`turns` 一致（把 `xk_131_test.go` 的比对逻辑从 4 组推广到全表）。

### 10.5 其余条目的现状修正

| 条目 | 文档原文位置 | 第四轮更正 |
|---|---|---|
| §6「会刷新 495」表 | `handlers/home.go:483` | ⚠️ **不准**：`home.go:483` 是 `homeAccelerate` 函数**定义处**，该处只发 `iYuanBao` **单个键**（`BuildIAttribute([][2]int32{{id, ...}})`），**不是**全量属性重发。家园加速不影响战斗属性，无需列入 |
| §6「会刷新 495」表 | `login.go:1223` | ⚠️ 行号已变：当前全量 495 推送点为 `login.go:1302`、`quest.go:401`、`handlers/equip2.go:202` |
| §6 心法重置行 | `handlers/xinfa.go:325` | ⚠️ 行号已变：清空在 `:325` 附近，补发在 `handlers/xinfa.go:334` |
| §5 玩家表 `iGrade`/`iJingjie` 行 | 「参与破防免疫换算」 | ⚠️ **需补注**：玩家 `st.Attrs` **不含** `iGrade`/`iJingjie`（建号只写 `levelGrowAttrKeys`），故 `fighteffect.go:723/746` 的「受击方等级」对**玩家**恒为 0，减伤率按 `grade=0` 代入（分母 `0×1.5+20=20`）→ 玩家免疫/全抗减伤率**显著高于**面板公式预期（实测偏差最大 **6.25 倍**）。这是**新增的独立缺陷**，见 §10.6 |
| §1.2 A-1 标题「13 键」 | 摘要表 | ⚠️ 已过时：当前**零**键错位（实测交叉表），不再是 11 键 |
| §9.2 `go test .` = ok | 方法说明 | ✅ 现成立：本轮 `go test .` 全量 **ok fs2server 165.975s**（临时测试已清理后执行） |

### 10.6 🆕 补充发现：玩家受击方的 `iGrade` 取不到（独立缺陷，不在原 14 条内）

**成因**：

- 面板侧 `iGrade` 走 `CharAttributes` 的 `{propIGrade, lv}`，即**角色等级**（`entergame.go`）；
- 战斗侧玩家的 `st.Attrs` **不含 `iGrade` 键**（建号 `LevelAttrs(60)` 只写 `levelGrowAttrKeys`，
  见 `quest.go:320-323`，其中不含 `iGrade`）；
- `fighteffect.go:723`（物理免疫/破防）与 `:746`（全抗）按**受击方** `iGrade` 代入公式
  `rate% = value^0.667 × 100 / (iGrade×1.5 + 20)`；
- 玩家作为受击方时 `AttrOf(target,"iGrade")` → `ok=false` → `grade=0` → 分母只有 20。

**实测偏差**：

```
物理免疫值=100   减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=12.00%  偏差=6.25x
物理免疫值=500   减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=37.00%  偏差=2.03x
物理免疫值=1000  减伤率 grade=0(战斗实况)=75.00%  grade=100(面板口径)=58.00%  偏差=1.29x
```

**影响面**：玩家与灵兽受击时的**物理免疫**（`iWuliMianyi`）与**全抗**（`iQuankang`）
减伤率被高估，且**面板显示的百分比与战斗实际生效值严重不符**。
（敌方与灵兽不受影响：`fightflow.go:531/828` 给它们显式写入了 `iGrade`。）

**建议**：玩家的战斗属性快照补入 `iGrade = st.Level`（与面板同源），
或在 `fighteffect.go:723/746` 处对玩家回退到 `p.St.Level`。

### 10.7 修复优先级（第四轮更新）

| 顺序 | 问题 | 理由 |
|---|---|---|
| 1 | **A-5**（祭剑暴击加成无效） | 玩家可见的承诺（技能描述 +60/+120/+190/+280）完全落空；改动极小（改 1 处 JSON） |
| 2 | **A-15**（两份副本无全量守卫） | 不修则 A-5 类问题会反复发生；这是唯一能永久堵住整类问题的手段 |
| 3 | **§10.6 玩家 `iGrade` 缺失** | 减伤率偏差最高 6.25 倍，且面板与战斗显示不一致 |
| 4 | **A-3 + A-4 + A-14**（死键 / 闸住的效果） | 需产品口径确认，确认后改动都很小 |
| 5 | **A-7 + A-8** | ✅ 已修复（本轮复验通过），无需再动 |
| 6 | **A-11** | 需数值口径确认，面板与战斗须同批改 |
| 7 | **A-12 / A-13** | 正面结论，无需改动 |

### 10.8 第四轮审核方法与遗留

1. **逐条回源码复核**：对 A-1…A-14 全部重新定位当前行号与实现，判定基于**当前**工作区而非历史快照；
2. **可执行交叉表**：生成「面板 495 全部键 vs 战斗 scope 全部键」的逐键对照，用真实建号基线
   （`LevelAttrs(60)` + 心法 6 条 10 级 + 完整开战装配含 `GearHPMax`/`GearMPMax`）构造，
   避免缺键造成的假差异；
3. **数据源溯源**：对 A-5 追查运行时真正读取的 JSON 路径（`by_group` vs `by_id`），
   并确认 `by_id.effects_detail` 在生产代码中无读取方；
4. **测试守卫盘点**：盘点现有关于技能数据一致性的守卫测试覆盖范围，确认 A-15 的必要性；
5. **工作区清洁**：临时测试文件 `zz_audit_check_test.go` 已删除；`go vet .` 退出码 0；
   `go test .` 全量通过（165.975s）；未修改任何已跟踪产品代码。

**本轮遗留的待确认项**：

1. §10.6 玩家 `iGrade` 的正确口径（补入属性表 vs 减伤处回退）——需与数值设计确认；
2. 祭剑 `iWuliBaoji` 与 `iWuliBaojiji` 是否应同时写（`fightcrit.go:49` 物理轨是**求和**兼容两者，
   只写其一即可生效，但写两个会双计）；
3. `by_id.effects_detail` 是否应继续保留（它是审计镜像，但极易与运行时源漂移）。

---

*本报告为只读审核产物，未对 `fs2_server` 产品代码做任何修改。所有「影响范围」描述基于代码路径推导与临时测试输出，真机行为请配合 §七 的验证方式复核。关联报告：`docs/combat_rpc_hpmp_audit.md`。*
