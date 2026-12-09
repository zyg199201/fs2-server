# 属性加成专项审计 — 核验清单（定稿待确认）

- **被核验文档**：`docs/attr_bonus_panel_vs_battle_audit.md`（666 行，mtime 2026-12-09 10:04）
- **核验基线**：文档撰写时的原始代码/数据。部分文件已被本轮修复改动，条目中标注"修复前/当前"。
- **判定口径**：
  - **属实**：原文说法与原始代码/数据一致；
  - **部分属实**：方向对，但数字、时点或范围需修正；
  - **误报**：原文的核心事实不成立；
  - **待确认**：本次未取得足够证据。
- **核验日期**：2026-12-09

---

## 一、总览

| 编号 | 结论 | 一句话 |
|---|---|---|
| A-1 | **部分属实** | 白名单机制属实；"13 键"是文档时点，C-8 后血蓝上限 2 键已生效，剩 11 键；装备实际 **23 键**，原文写 22 |
| A-2 | **属实** | 快照口径确实只有 8 条心法进战斗；紫薇的 `iHpMax/iMpMax` 已被 C-8 部分修复 |
| A-3 | **属实** | `iMingzhong` 无任何战斗读取方 |
| A-4 | **属实** | `iDefence/iFashuKangxing` 通用减伤被 `IsEnemyUnit` 闸在敌方 |
| A-5 | **属实** | `iPhysicalCrit` 是死键；客户端 desc 为 60/120/190/280/280，原始 JSON 统一 280 |
| A-6 | **误报** | `-1` 是未装备内丹的 20 格收纳区，不是英雄属性槽 |
| A-7 | **属实** | 406 暴击等级只用裸值；402 六字段只含 stat_mod，漏内丹；客户端 `net/summon.lua` 确认六字段映射 |
| A-8 | **属实** | 心法重置只发 `sendUpdateXinfa`，不重发 495 |
| A-9 | **误报** | 升级与登录主路径都在 `Normalize()` 后立即发 495 |
| A-10 | **误报** | 当前配置里两个键各 0 条，"各 18 条"不成立；静默丢弃机制本身存在 |
| A-11 | **属实** | 内丹百分比按裸 `MaxHP/MaxMP` 折算 |
| A-12 | **属实** | 灵兽面板与战斗同源（A-7 是唯一例外） |
| A-13 | **部分属实** | 敌方无属性面板成立；但 `fight_prop_wnd` 只有 hero/summon 两套属性映射，fabao 仅按钮/等级，原文"hero/summon/fabao"括注有误 |
| A-14 | **属实** | 敌方 `iMingzhong` 写入后无读取方 |

**统计**：属实 9、部分属实 2（A-1/A-13）、误报 3（A-6/A-9/A-10）。

---

## 二、逐条清单

### A-1 装备/心法 13 键"面板涨、战斗不涨"

- **原文**："玩家装备/心法的攻击·防御·速度·五行·血蓝上限共 13 个属性键，面板显示但战斗完全不生效"；"装备 22 键与心法 21 键的差集"。
- **实际**：
  - 面板 `CharAttributes` 全量合并 `EquipAttrBonus` + `XinfaAttrBonus`；
  - 战斗 `BattleCritEquipAttrs` 修复前只保留 10 键白名单（6 暴击 + 法穿/法抗/破防/物免），`baseAttrs` = `st.Attrs + 快照`；
  - `equip_rules.json` 的 `attrFields` 定义 **23 键**；解析 6 个 `info_newequip_config_s*.lua.dec` 后，23 个字段全部被使用（每个字段出现 3456 次），原文"装备 22 键"**错误**；
  - 上一轮 C-8 后 `iHpMax/iMpMax` 已通过 `GearHPMax/GearMPMax` 进入 `unitMaxHP/MP`，**当前剩余 11 键**（攻击、防御、速度、4 强、4 抗）。
- **证据**：`combat_rules.go` `BattleCritEquipAttrs`（修复前）、`fightflow.go` `baseAttrs`、`entergame.go` `CharAttributes`、`equip2_attr.go` `EquipAttrBonus`、`equip_rules.json.attrFields`、`embed/info/info_newequip_config_s1..s6.lua.dec`。
- **结论**：**部分属实**。机制与"战斗不生效"方向成立；"13 键"是文档时点，当前 11；装备实际 23 键，原文 22 是错的。

### A-2 心法 21 条映射只有 8 条进战斗

- **原文**："21 条映射只有 8 条进战斗（10013-10020），基础 12 条（10001-10012）全部不进"。
- **实际**：`XinfaAttrBonus` 确有 21 个 `add`；修复前 `BattleCritEquipAttrs` 白名单只保留 `iWuliBaojiji/iWuliBaojidu/iWuliPofang/iWuliMianyi/iFashuBaoji/iFashuBaojidu/iFashuChuantou/iFashuKangxing` 8 个心法键；10001-10012 的 `iAttack/iDefence/iSpeed/iQiang*/iKang*/iHpMax/iMpMax` 不在快照。紫薇的 `iHpMax/iMpMax` 当前经 C-8 进入上限，但不在 `BattleCritAttrs`。
- **证据**：`xinfa_config.go:226-301`、`combat_rules.go` 白名单（修复前）、`combat_rules.go` `GearHPMaxBonus/GearMPMaxBonus`（当前）。
- **结论**：**属实**（按"战斗快照"口径）；紫薇的"战斗完全不涨"已被 C-8 部分修复。

### A-3 命中 `iMingzhong` 是纯面板键

- **原文**："玩家侧没有任何 `AttrOf(fid,"iMingzhong")` 读取方；`#k(iMingzhong)` 引用 0 次"。
- **实际**：全仓只有 `entergame.go:283`（面板）、`fightflow.go:678`（敌方 scope）、`migrate.go:159`（导入）、`quest.go:273`（升级属性列表）；`hitChanceFor` 只读 `iKangshui/iQianghuo/iQiangdi/iQiangfeng`；JSON 中 `#k(iMingzhong)` 0 次。
- **证据**：`grep -rn iMingzhong`、`fighteffect.go:423-448`。
- **结论**：**属实**。

### A-4 防御/法抗通用减伤只对敌方

- **原文**："`iDefence` 与 `iFashuKangxing` 的通用减伤只对敌方生效；玩家/灵兽面板的防御与法抗不提供任何通用减免"。
- **实际**：`fighteffect.go:696` `if e.ctx.IsEnemyUnit(target)` 包住物理防御与法术抗性两条曲线；注释明写"玩家/灵兽/法宝目标完全不变"。
- **证据**：`fighteffect.go:693-707`。
- **结论**：**属实**。

### A-5 祭剑等 5 技能写 `iPhysicalCrit`

- **原文**："`iPhysicalCrit` 全仓零命中；1110301-1110305 的 value 统一 280，desc 分别 60/120/190/280/280"。
- **实际**：Go 代码 0 命中；原始 `skills_data.json` 的 1110301-1110305 `effects_detail` 里 `buff.attr="iPhysicalCrit"`、`value=280`；`critLevel` 只读 `iWuliBaojiji/iWuliBaoji/iFashuBaoji`；客户端 `info_skill_config.lua.dec` 的 1110301-1110305 `desc` 明确为 +60/+120/+190/+280/+280，原始 JSON 统一 280 与客户端不符。
- **证据**：`grep -rn iPhysicalCrit`、`skills_data.json`（原始 sha256 `c8b50ad6...`）、`fightcrit.go:46-58`、`_offline/exported/data/info/info_skill_config.lua.dec:23602/23624/23646/23668/23690`。
- **结论**：**属实**。数值以客户端 desc 为准（60/120/190/280/280）；当前工作区已按此修正。

### A-6 英雄内丹（owner=-1）

- **原文**："英雄内丹（owner=-1）的属性既不在 495 面板、也不进战斗"；"玩家把内丹装到英雄身上 → 属性一点不加、面板也不显示"。
- **实际**：`-1` 是客户端 `summon_neidan_panel` 的 **20 格内丹收纳区**（`_max_frame_cap=20`、`ask_open_neidan_wnd` 对未开格消耗开启、灵兽内丹格在 `wnd_summon` 下按境界开启）；`info_neidan_item` 的 desc 明确"不可与…共存于**一只灵兽**"；`NeidanBonus` 只遍历 `st.Summons` 匹配 `OwnerID==summonID`，`-1` 不匹配是正确行为；`pushSummonInfo` 对 `-1` 直接 return 也合理（收纳区没有 406）。
- **证据**：客户端 `summon_neidan_panel.lua.dec:1401/1414/1458/1732`、`info_neidan_item.lua.dec`、`neidan_attr.go:15-57`、`handlers/neidan.go:379-382`。
- **结论**：**误报**（把收纳区当成英雄属性槽）。服务端"英雄内丹格"命名是误导，已改名 `NeidanStorageOwnerID`/"内丹收纳格"。

### A-7 灵兽 406/402 暴击字段漏内丹

- **原文**："406 的 `phy_baoji`/`magic_baoji` 只发裸值；402 的 6 个字段只含 stat_mod，不含内丹"。
- **实际**：修复前 `summon_payload.go` 的 `phy_baoji/magic_baoji` 用 `s.PhyBaoji/s.MagicBaoji`；`summonElementMap` 只用 `SummonPanelAttrs`；内丹 tips 存在"物理/法术暴击程度、物理破防等级、物理免疫等级、法术穿透等级、法术抗性等级"等中文名，`prop_to_name` 有对应 key，`NeidanBonus` 可产出这些键。
- **证据**：`summon_payload.go:102-103`（修复前）、`handlers/summon.go:319-331`（修复前）、`info_neidan_tips.lua.dec`、`data_prop_rule.lua.dec:96-103`、客户端 `net/summon.lua.dec:49/92`（406 的 `phy_baoji` → `iWuliBaojiji`）、`net/summon.lua.dec:181-186`（402 六字段映射到 `iWuliBaojidu/iWuliPofang/iWuliMianyi/iFashuBaojidu/iFashuChuantou/iFashuKangxing`）。
- **结论**：**属实**。当前已改。

### A-8 心法重置后不重发 495

- **原文**："重置心法后，面板仍显示重置前的攻击/防御/五行/暴击值"。
- **实际**：`handlers/xinfa.go:325` 清空 `st.Xinfa.Levels`，`:331` 只 `sendUpdateXinfa`，没有 `sendEquipAttrs`；学习路径 `:269` 有。
- **证据**：`handlers/xinfa.go:315-332`、`:265-269`。
- **结论**：**属实**。当前已补。

### A-9 境界提升不重发 495

- **原文**："`Normalize()` 的调用点没有配套的 495 推送；升境界后面板要等下次登录才更新"。
- **实际**：升级路径 `quest.go:346-353`：`if levels > 0 { st.Normalize(); ... BuildIAttribute(CharAttributes(st)) }`；登录路径 `login.go:1176 sendEnterGame` 内 `1190 Normalize()` → `1246 BuildIAttribute`。主路径都不 stale。
- **证据**：`quest.go:346-353`、`login.go:1190/1246`。
- **结论**：**误报**。

### A-10 旧套装 `iKangWuliBaojidu`/`iKangFashuBaojidu`

- **原文**："`equip_rules.json` 的 collect 段里两个键各 18 条；`prop_rule` 没有；静默丢弃"。
- **实际**：当前 `equip_rules.json` 全文件这两个键 **各 0 次**；`attrFields` 只有 `iKangWuliBaoji`/`iKangFashuBaoji`。`mergeAttrBonus` 的 `PropNameToID` 失败分支确实静默 `continue`。
- **证据**：Python 解析 `equip_rules.json`、`entergame.go:337-357`、`prop_rule.go`。
- **结论**：**误报**（数据前提不存在）；"未知属性名静默丢弃"的机制属实。

### A-11 内丹百分比按裸上限折算

- **原文**："内丹 `iHpMax/iMpMax` 百分比折算基数用裸 `MaxHP`"。
- **实际**：`neidan_attr.go:40-50` 的 `iHpMax`/`iMpMax` 分支取 `sum.MaxHP`/`sum.MaxMP`。
- **证据**：`neidan_attr.go`。
- **结论**：**属实**。

### A-12 灵兽面板与战斗同源

- **原文**："灵兽侧是全项目最干净的一段，面板与战斗同源"。
- **实际**：面板 `SummonPanelAttrs + NeidanBonus`；战斗 `registerSummonStatMods` + `NeidanBonus`；`applyAttrMod` 全键叠加。
- **证据**：`summon_payload.go:58-69`、`fighttrigger.go:758-781`。
- **结论**：**属实**（A-7 是例外）。

### A-13 敌方没有属性面板

- **原文**："客户端 166 文件里仅 `fight_prop_wnd`（hero/summon/fabao），敌方无面板"。
- **实际**：`fight_prop_wnd.lua.dec` 只有 `hero_prop_mapping_rule` 与 `summon_prop_mapping_rule` 两套属性映射；fabao 只有 `set_fabao` 按钮/图片/等级（`btn_fabao`、`wnd_fabao_level`），没有属性表；全文件 `prop_mapping_rule` 出现 4 次（2 定义 + 2 使用），没有 fabao/敌方映射。敌方无属性面板成立。
- **证据**：`fight_prop_wnd.lua.dec:3/80/195-206/457-471`；`grep -c prop_mapping_rule = 4`；`find . -name "*.lua.dec" | wc -l = 83`，另有 83 个 `.lua`，合计 166 文件，与原文"166 文件"一致。
- **结论**：**部分属实**。敌方无面板成立；原文"hero/summon/fabao"括注里的 fabao 不准确。

### A-14 敌方 `iMingzhong` 死键

- **原文**："`fightflow.go` 写入 `m["iMingzhong"]`，全仓无读取方"。
- **实际**：`fightflow.go:678` 写入；全仓无 `AttrOf(_, "iMingzhong")` 读取。
- **证据**：grep。
- **结论**：**属实**。

---

## 三、文档级论断核验

| 位置 | 原文 | 结论 | 说明 |
|---|---|---|---|
| §1.1 | 灵兽侧最干净；玩家侧两套口径 | 属实 | A-7 是灵兽侧例外 |
| §1.3 | 严重 6 / 一般 5 / 提示 3 | 属实 | 14 条计数正确 |
| §2 | 面板全量、战斗白名单 10 键 | 属实 | 修复前代码一致 |
| §5 | 玩家 `iHpMax/iMpMax` 仅基础值 | 部分过时 | C-8 后已进上限；其余行成立 |
| §6 | 495/406 刷新覆盖表 | 部分过时 | 结论多数对；`login:1223→1246`、`quest:223→353`、`state:754→779`、`neidan:377→379`；"内丹炼化（1537）不刷新 406"是误报——1537 的 `neidanProduceHero` 产出到收纳区 `heroNeidanOwnerID`，不改变已装备灵兽的内丹；714-716 的拖拽装备/卸下路径有 `pushSummonInfo` |
| §7 | "已确认问题"含 A-6/A-9/A-10 | 需修正 | 三条应移出或降级 |
| §8 | 修复优先级把 A-6/A-10 排前 | 需调整 | 基于误报 |
| §9.2 | `go test .` = ok | 当前不成立 | 当前全量仅 escort 两个并发用例失败（单独跑 PASS） |
| §9.2 | collect 两键各 18 条 | 不成立 | 实际各 0 条 |
| §9.2 | `iPhysicalCrit` 5 处、stat_mod 8 键、buff 8 键 | 属实 | 已用 Python 复核 |
| §9.3 | 临时测试已删除 | 无法复核 | 但 A-1/A-2/A-5/A-6 的静态路径已逐条复核 |

---

## 四、已实施改动的影响评估

| 改动 | 依据 | 建议 |
|---|---|---|
| `combat_rules.go` 的 `BattleEquipAttrs/PlayerBonusAttrs/BattleCritEquipAttrs` 全量快照 | A-1/A-2 属实部分 | **保留**（待你确认） |
| `xinfa_battle_internal_test.go` 断言反转 | A-1 | **保留** |
| `skills_data.json` 祭剑改 `iWuliBaoji` | A-5 属实 | **保留**；数值 60/120/190/280/280 已与客户端 `info_skill_config` desc 核对一致 |
| `summon_payload.go` 暴击等级叠加 `merged` | A-7 属实 | **保留** |
| `handlers/summon.go` 的 `summonElementMap` 加 `st` 并合并内丹 | A-7 属实 | **保留** |
| `handlers/xinfa.go` 重置补 `sendEquipAttrs` | A-8 属实 | **保留** |
| `entergame.go` 未知属性名日志 | A-10 的机制部分 | **保留** |
| `neidan_attr.go`/`state.go`/`handlers/neidan.go` 命名澄清 | A-6 误报 | **保留命名更正**；已撤回"给英雄加内丹属性" |
| A-9/A-10 的代码修改 | 误报 | **未实施** |

---

## 五、待确认项

1. **A-7 的 402 六字段**：内丹确实能给这 6 个键，客户端 `net/summon.lua.dec:181-186` 也确认映射；但是否应在面板显示、显示在哪一栏，需产品确认。
2. **§9.2 的 `go test .` 声明**：无法回溯文档时点；当前全量有并发新增 escort 两个用例失败（单独跑 PASS）。
3. **你看到的其他错误**：请直接点名，我逐条回源码/客户端补证。
