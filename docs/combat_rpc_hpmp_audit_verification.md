# 《战斗 RPC 推送 与 头顶 HP/MP 显示》审核报告 — 核验结论

- **被核验文档**：`docs/combat_rpc_hpmp_audit.md`（832 行，51 KB，mtime 2026-12-09 08:30）
- **核验对象**：报告列出的 23 条问题（B-1/B-2、C-1~C-10、M-1~M-6、N-1~N-5）及其"未发现问题"清单
- **核验基线**：当前工作区源码（`login.go` mtime 2026-12-09 08:39，晚于文档 9 分钟）
- **核验方式**：逐条比对行号与代码原文；全仓 grep 验证"唯一写入/删除点"类断言；独立复跑 `go vet ./...`
- **核验性质**：只读。未修改任何产品代码，未新增测试文件

---

## 一、总体判定

**技术结论基本属实。** 23 条问题中：

| 判定 | 条数 | 说明 |
|---|---|---|
| ✅ 完全属实 | 20 | 行号、代码内容、机制描述均与当前源码一致 |
| ⚠️ 基本属实、有偏差 | 3 | B-2、M-3（`login.go` 行号漂移 +10）；C-2（"永远到不了 100"未限定条件） |
| ❌ 不属实 | 0 | 未发现凭空捏造或方向性错误的结论 |

另有 **3 处表述不严谨** 和 **1 个硬性格式缺陷**（32 处代码块围栏损坏），详见第三节。

文档自述的"只读"可信：当前 `git status --porcelain` 共 466 项，其中已跟踪修改 **88 项**，与文档 §5.2 的"交付前后均为 88"完全一致。

---

## 二、逐条核验

> 判定口径：**✅** = 行号与代码原文一致、机制成立；**⚠️** = 缺陷成立但文档描述有偏差；**❌** = 结论不成立。

| 编号 | 文档核心结论 | 核验 | 实据 |
|---|---|---|---|
| B-1 | `fs.Sessions` 不随顶号重绑，战斗帧投给死连接 | ✅ | `grep` 全仓仅 `fightflow.go:1388` 写入 `fs.Sessions`、`fightturn.go:629` 删除；`login.go:693-698` 只 `registerSession` + 关旧连接；`fightparty.go:286-301` 命中 `fs.Sessions` 即 `return` |
| B-2 | 旧连接 logout 无 `owned` 守卫就 `killTurnTimer` | ⚠️ | 缺陷成立：`login.go:1391-1393` 确无守卫；`fightturn.go:285-294` 永久置位；`fightturn.go:371-373` 直接 return。**但行号漂移 10 行**（文档 1377-1383 → 实际 1391-1394）；**影响范围被低估**（正常掉线同样触发，见 3.2） |
| C-1 | 灵兽钳制用裸 `s.MaxHP`，上报用 `hpMaxWithMods` | ✅ | `fightturn.go:2953` 用 `s.MaxHP`；`fightflow.go:829` 用 `hpMaxWithMods`；`fightflow.go:854-872` 叠加 `StateAttrMods` + `SummonAttrMods` |
| C-2 | 满血灵兽 `iHpPercent` 到不了 100 | ⚠️ | 机制成立：`fighteffect.go:4799-4812` 分母含 mods、分子被 C-1 钉住；`10000*100/42106=23` 计算正确。**"永远"需限定为"带 iHpMax 加成的灵兽"**（无 mods 时可达 100） |
| C-3 | 开战 15 帧裸上限、受伤后叠加上限 | ✅ | `fightflow.go:1508` HP 含 mods / MP 裸值；`fightflow.go:1525` 灵兽全裸；`fighttrigger.go:955-970` 换宠同裸 |
| C-4 | `MPInfo` 玩家分支不套 `mpMaxWithMods` | ✅ | `fightflow.go:903-905` 返回 `p.MP, p.MaxMP`；对照 `HPInfo` `fightflow.go:836` 用了 `hpMaxWithMods`。文档已诚实标注"玩家路径当前潜在不可见" |
| C-5 | `applyPlan` 三处 `"mp"` 分支无上限钳制 | ✅ | `fightturn.go:2938-2942`（玩家）、`2957-2962`（灵兽）、`2982-2987`（敌人）均只钳下限；对照 `"hp"` 玩家分支 `2927-2937` 有上限 |
| C-6 | Linger 回蓝行值未钳位、百分比用钳后值、`maxMP` 缺 `>0` 守卫 | ✅ | `fightturn.go:1602-1612`、`1672-1680` 均只判 `ok`；`1610`/`1679` 直接除；`1617`/`1632`/`1686` 等其他分支都有 `maxHP > 0` |
| C-7 | 玄关 MP 行不生成 `15 iMpPercent` | ✅ | `xuanguan_mechanics.go:1084` 产出 `Kind:"mp"`；`1376-1395` 只统计 `Kind=="hp"`。全仓 `iMpPercent` 产物中无玄关机制路径 |
| C-8 | 装备/心法 `iHpMax`/`iMpMax` 只进面板、不进战斗上限 | ✅ | `entergame.go:303-304` 合并面板；`combat_rules.go:193-207` 白名单剔除；`fightflow.go:1321-1322` 取 `pst.HPMax` 原值。支撑数据：`xinfa_config.go:269-272` 紫薇 → `iHpMax`/`iMpMax`；`equip_rules.json:113-114` 同 |
| C-9 | `FinishFight` 取 `sess.battle` 而非传入 `fs` | ✅ | `fightflow.go:1723-1727` 首行 `fs := sess.battle`；调用点 `fightturn.go:568/726/947/964/992/1072/1300` 全部存在 |
| C-10 | `StartPartyFight` 无"已在战斗中"守卫 | ✅ | `fightflow.go:1278-1281` 仅校验 leader/actor/State 非空；`server.go:404-406` 的 `IsInBattle` 依赖 `sess.battle` |
| M-1 | 重登后 325/324 被丢弃、活跃分母仍算它 | ✅ | `fightturn.go:405`、`fightflow.go:1648-1650` 均要求 `sess.battle != nil`；`fightparty.go:247` 只按 `Sessions[uid]==nil` 剔除 |
| M-2 | 66/6 用活跃集合、18/19/16 用全量集合 | ✅ | `fightturn.go:1189/1200` 用 `activeParticipantUIDs()`；`1193-1195` 走 `broadcastBattle` → `playerUIDs()`；开战段 `fightflow.go:1581/1592/1602` 用 `playerUIDs()` |
| M-3 | `unregisterSession` TOCTOU | ⚠️ | 机制成立：`login.go:1342` 取值、`1355-1363` 同步落盘、`1384-1386` 使用；`server.go:423-427` 无条件 delete。**行号漂移 +10**（文档 1332/1374-1376 → 实际 1342/1384-1386） |
| M-4 | 收场帧优先取 `fs.Sessions[uid]` | ✅ | `fightflow.go:1808-1813` 先 `lookupSession`，再被 `fs.Sessions[uid]` 覆盖 |
| M-5 | 无整场战斗超时兜底 | ✅ | `fightturn.go:36` 回合级 60s；`server.go:65` 连接级 90s；未检到整场级定时器 |
| M-6 | 开战 15 帧玩家 MP 裸值、灵兽全裸；`fp.MP` 不随 mods 重算 | ✅ | `fightflow.go:1376-1379` 只重算 HP；`1508` MP 裸值；`1525` 灵兽全裸 |
| N-1 | 百分比用 int32 | ✅ | `fightturn.go:3281`、`xuanguan_mechanics.go:1387` 均为 int32 运算；除数有 `>0` 守卫 |
| N-2 | 同生共死复活百分比口径 | ✅ | `xuanguan_mechanics.go:1445` 置满血；`1447-1450` 用 `hp`（gain）而非 `e.HP` |
| N-3 | `int32` 转换无钳位 / 导入无范围校验 | ✅ | `fightflow.go:1321-1322` 直接 `int32(pst.HPMax)`；`migrate.go:119-124` 直接 `uint32(n)` |
| N-4 | `iHp`/`iMp`/`iHpMax`/`iMpMax` 客户端无监听 | ✅ | `fighter.lua.dec:125-134` 只挂 `iHpPercent`/`iMpPercent`；`战斗流程发包顺序手册.md:373` 明确记载白名单 |
| N-5 | `remain*100/maxHP` 向零截断 | ✅ | `fighteffect.go:4811`；`remain ∈ [0,maxHP]`，最大偏差 1 个百分点 |

**"未发现问题"12 条抽查**：第 1、3、4、5、6、7、8、9、10、12 条均可对上行号与代码（第 1 条 `fightturn.go:239-247/256-262`；第 3 条 `fightflow.go:1375/1377-1379`；第 4 条 `fightparty.go:52-53`；第 7 条 `fightflow.go:867-871/886-890`；第 9 条 `fightflow.go:914-925`）。第 11 条表述不准确，见 3.4。

---

## 三、偏差明细

### 3.1 `login.go` 行号漂移 +10

文档 §2.1 B-2 与 §2.3 M-3 引用：

| 文档引用 | 当前实际 | 差异 |
|---|---|---|
| `login.go:1332`（`owned :=`） | `login.go:1342` | +10 |
| `login.go:1349-1352`（`SavePlayer`） | `login.go:1354-1363` | +5~+11 |
| `login.go:1374-1376`（`unregisterSession`） | `login.go:1384-1386` | +10 |
| `login.go:1377-1383`（`killTurnTimer`） | `login.go:1391-1394` | +14 |

原因可确定：`login.go` mtime 为 **2026-12-09 08:39:49**，晚于文档 mtime **08:30:51**，文档生成后该文件又被改动（新增注释/逻辑），行号整体下移。核验完成后该文件仍在被并发修改（08:44:22 又出现一版：`owned` 移到 1354、`killTurnTimer` 移到 1404），因此**对该文件不应依赖行号，改用函数名定位**。**缺陷本身仍存在**：`killTurnTimer` 调用处依然没有 `owned` 守卫。

### 3.2 B-2 影响范围被低估，修复建议不充分

文档把 B-2 限定为"顶号旧连接"场景。实际代码路径更宽：

- `exitPlayerFromFight`（`fightturn.go:543-673`）在多人战斗中只 `delete(fs.Sessions, uid)`（:629），**不清 `sess.battle`**；
- `logout` 随后在 `login.go:1391` 无条件 `killTurnTimer()`；
- 因此**正常掉线/逃跑**（`owned=true`）同样会把共享战斗的 `TurnTimerKilled` 永久置位。

文档建议的 `if sess.battle != nil && owned { killTurnTimer() }` 只能修顶号路径，**修不了正常掉线**。更合适的修法是：生产路径不再调用 `killTurnTimer`（该函数注释本身写明"测试收尾断链专用"），或仅在 `fs.Finishing || !fs.Active` 时调用；`TurnTimerKilled` 若保留，应按回合重置而非按战斗永久。

### 3.3 §3.3 第 2 条"逐个核查了全部站点"不准确

文档列了 11 处百分比站点后断言"仅 `fightturn.go:1610/1679` 两处缺 `maxMP>0`"。实际全仓 `* 100 /` 站点至少还有 6 处未列：

- `fighteffect.go:1535`（`emitMP`，有 `maxMP<=0` 守卫）
- `fighteffect.go:2339`（有 `maxHP>0` 守卫）
- `fightturn.go:1858`（有 `mx>0` 守卫）
- `fightturn.go:2101`（外层 `2076` 有 `maxHP<=0` 守卫）
- `fightturn.go:2624`（`2614` 有 `maxHP<=0` 守卫）
- `fightturn.go:2844`（`2838` 有 `maxHP>0` 守卫）
- `fighthandler.go:793`（`690-694` 有 `maxMP<=0` 守卫）

抽查后结论仍然成立（确实只有 1610/1679 缺守卫），但"逐个核查全部"的措辞与事实不符，建议改为"抽查了主要站点"。

### 3.4 "客户端只消费 iHpPercent/iMpPercent"过度概括

文档 §3.3 第 11 条与 N-4 写成"客户端只监听/只消费这两个"。实际 `fighter.lua.dec` 还监听 `name`、`name_color`、`weapon`、`cDepart`、`force`、`order`（手册 `373` 行自己就列了这 8 个）。就**血蓝表现**而言结论成立，但绝对化表述与文档自身引用的手册冲突，应改为"血蓝表现只消费这两个"。

### 3.5 硬性格式缺陷：32 处代码块围栏损坏

全文 32 个代码块使用 ` ``go ` / ` `` ` 开头、`` `@ `` 结尾，而非合法的 ``` ```go ``` / ``` ``` ```。行号：

`69, 83, 120, 145, 163, 175, 188, 199, 215, 228, 250, 265, 281, 295, 315, 326, 341, 379, 385, 402, 417, 423, 432, 442, 468, 489, 530, 571, 615, 635, 655, 697`

后果：在标准 Markdown 渲染器里这些块不会成为代码块，反引号与 `@` 会直接暴露在正文中，整份报告的可读性严重受损。这是文档目前最需要先修的问题——**不是技术结论错误，而是交付形态不合格**。

### 3.6 C-1/C-2/C-3 的"23%""1/4"是特定样例

`23%` 来自 `MaxHP=10000 + 圣血 32106`（10000/42106≈23.7%）。正文已在证据小节标注该例，但摘要与标题写成通用结论。建议在标题或首句加"以 910 圣血 +32106 为例"。同理"最大血量只有应值的 1/4 左右"取决于 mods 大小。

---

## 四、无法独立复核的部分

1. **7 个临时测试的实际输出**：`zz_tmp_audit_verify_internal_test.go` 已按文档说明删除，无法复跑。但 C-1/C-2/C-3/C-4/C-5/C-7/C-8 的代码路径唯一，静态推导可复现其数值（`42106`、`23`、`100500`、`12010` 均与代码自洽）。
2. **真机/客户端行为**：血条观感、重登后界面静止、蓝条溢出等属于运行时表现，本次只核代码路径。
3. **`go test ./test/...` 的 3 项历史失败**：无法回溯到文档撰写时刻；当前工作区未复跑该套件。
4. **C-8 的产品口径**：装备/心法 `iHpMax`/`iMpMax` 是否应计入战斗上限，属产品决策，代码只能证明"当前不计入且两套口径并存"。
5. **`skills_data.json` 中 `iMpMax` 的"buff 型 0 处"**：已确认总数 12 处，未逐条区分 stat_mod / buff 类型。

**已独立复核并通过**：`go vet ./...` 退出码 0、无输出（与文档 §5.2 一致）；`git status --porcelain` 已跟踪修改 88 项（与文档一致）。

---

## 五、修复路线建议（供头脑风暴选型）

| 路线 | 做法 | 优点 | 代价/风险 |
|---|---|---|---|
| **A. 最小补丁** | 按 §4 优先级逐条修：B-1/B-2 → C-1~C-3 → C-4~C-6 → 其余 | 改动小、可分批上线、每批可独立回滚 | 4 套上限口径仍在，同类问题会复发；C-9/C-10 的会话不一致仍在 |
| **B. 单一真值源重构** | 先建 `BattleUnitMaxHP/MP(fid)`，把 `HPInfo`/`MPInfo`/`applyPlan`/开战 15 帧/百分比全部改为调用它 | 根治 C-1~C-6、M-6；后续新增效果不会再分叉 | 一次改动面大，需要完整回归；阻塞项修复被拖到重构之后 |
| **C. 阻断优先 + 真值源收敛（推荐）** | 分四批：P0 修 B-1/B-2/M-3；P1 建真值源并迁移血蓝全部调用点；P2 修 C-9/C-10/M-1/M-2/M-4/M-5；P3 修 N 系列 | 阻断项最快止血；根治项独立成批、可单独回归；风险与收益平衡 | 需要两次回归窗口；P1 期间要冻结血蓝相关新改动 |

**推荐 C 的理由**：B-1/B-2 是"一场战斗直接僵死"的阻断项，修复面很小，没有理由等重构；而 4 套上限口径是 10 条严重项的共同根因，只打补丁会让 C-1/C-2/C-3/C-4/C-5/C-6/M-6 反复回潮。两者分开做，既能快速止血，又能一次性收口。

### C 路线的批次清单

**P0 阻断止血（预计 0.5~1 天）**

1. B-1：新增 `rebindSession(uid, sess)`：顶号时把 `fs.Sessions[uid]` 指向新 session、回填 `sess.battle`；`sendBattleTo` 命中已关闭连接时回落 `lookupSession`。
2. B-2：移除 logout 中的生产 `killTurnTimer` 调用，改为 `fs.Finishing || !fs.Active` 条件；`TurnTimerKilled` 若保留，按回合重置。
3. M-3：`unregisterSession(uid, sess)` 在持锁状态下比较 `byUID[uid] == sess` 再删除。
4. 验收：重登战斗 e2e（新连接收到帧、回合 60s 仍推进）、正常掉线多人战斗不僵死。

**P1 血蓝口径收敛（预计 1~2 天）**

1. 新增 `BattleUnitMaxHP(fid)` / `BattleUnitMaxMP(fid)`，融合状态层 mods + 灵兽 `stat_mod` +（按 C-8 决策）装备/心法。
2. `HPInfo`/`MPInfo`/`applyPlan` 钳制/开战 15 帧/`hpPercentAfter`/玄关百分比全部改调用这两个函数。
3. 三处 `"mp"` 分支补上限钳制；`1610/1679` 补 `maxMP > 0` 并把行值改为有效增量。
4. 玄关补 `iMpPercent`。
5. 验收：C-1~C-7、M-6 的单测；真机灵兽满血血条 = 100%、玄关蓝条随扣蓝下降。

**P2 会话与收场一致性（预计 0.5~1 天）**

1. `FinishFight(fs, sess, win)` 强制传入持有者。
2. `StartPartyFight` 增加 `IsInBattle` 硬守卫；`IsInBattle` 改查战斗登记。
3. `activeParticipantUIDs` 增加连接有效性；统一 66/6 与 18/19/16 口径。
4. 增加整场战斗超时兜底。
5. 验收：重登、重复入场、队友暂离三套场景测试。

**P3 健壮性（可择期）**

int64 百分比、`int32` 转换钳位、迁移范围校验、死通道裁剪开关。

### C-8 需要产品先定口径

- **口径 A（推荐）**：装备/心法 `iHpMax`/`iMpMax` 计入战斗上限，与面板一致；
- **口径 B**：面板也去掉这两项加成，战斗保持现状。

未定之前，P1 的 `BattleUnitMaxHP/MP` 先按"状态层 + 灵兽 stat_mod"实现，把装备/心法作为可插拔的第三项。

---

## 六、核验方法

1. 逐条按文档"位置"小节取源码行，比对代码原文与文档引用的代码块。
2. 对"全仓唯一"类断言（`fs.Sessions` 写入/删除、`.battle=` 赋值、`TurnTimerKilled`）用 `grep -rn` 全仓复核。
3. 对"数字结论"（23%、42106、100500、12010）按代码公式手算复核。
4. 对"全部站点"类断言，用 `grep -rn "\* 100 /"` 列出全量站点后逐点抽查守卫。
5. 独立复跑 `go vet ./...`（正确捕获退出码）；对比 `git status --porcelain` 的已跟踪修改数。
6. 未修改产品代码；本文件为新增核验报告。

---

*核验日期：2026-12-09。所有"实际行号"以当前工作区为准；`login.go` 在文档生成后有过改动，引用该文件时请以本报告 3.1 节的行号为准。*
