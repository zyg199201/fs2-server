# 封神2 战斗服务端审核报告：战斗 RPC 推送 与 头顶 HP/MP 显示

- **审核对象**：`E:\封神2\fs2_server`（Go module `fs2server`）
- **审核范围**：
  1. 战斗内 RPC 推送：推送对象（越权/串号/重连）、字段填充（声明 vs 赋值语义）、并发与状态一致性、断线/重连/重复入场/超时等异常边界；
  2. 战斗中各单位头顶 MP/HP 显示：数值来源与计算、上限/负值/溢出钳制、下发时机与覆盖、单位覆盖范围、与内部权威战斗状态的一致性。
- **审核性质**：审核阶段**只读**；后续「修复」阶段的代码改动与验证结果见 §6。审核阶段自建的临时验证测试 `zz_tmp_audit_hpmp_internal_test.go` 已删除（见 §5）。
- **审核日期**：2026-12-09
- **证据口径**：每条结论均以**当前工作区代码逐行复核**、**本次自跑测试的实测输出**、或**客户端反编译脚本的消费点**为依据。`docs/` 下已有的 `combat_rpc_hpmp_fix_report.md` / `combat_rpc_hpmp_audit_verification.md` / `combat_rpc_hpmp_fix_reaudit.md` 仅用于定位「改过哪里」，**不作为「已修复」的证据**。
- **客户端证据目录**：`E:\封神2\_offline\exported\game\...`（只用于核对字段语义，不做全面客户端审计）。

---

## 1. 结论摘要

### 1.1 一句话结论

战斗推送的**对象隔离**（67/70/66/6 按 owner 单发）与**核心数值口径**（`unitMaxHP/unitMaxMP`、`battlePct`、`clampUnit`）在当前代码里已经收敛，既有 23 条历史问题的主要修复确实存在；但本轮仍发现 **1 条阻断级重连缺陷**（顶号后客户端根本没有进入战斗态，服务端后续帧被客户端直接丢弃）、**1 条严重字段语义错位**（状态 buff 的 `15 iHpMax/iMpMax` 下发的是「增量」，客户端按绝对值落库，属性面板血蓝上限被写成几百点），以及 **6 条一般/提示级一致性缺陷**（上限变化不刷新头顶百分比、同回合 DOT+HOT 百分比不累计、玄关复活 MP 双端不一致、收场延迟窗口重连、跨 goroutine 状态读写未统一加锁、组流失败不回溯前置副作用）。

### 1.2 问题清单（按严重级别排序）

| 编号 | 级别 | 标题 | 位置 | 影响（一句话） |
|---|---|---|---|---|
| **H-1** | **阻断** | 战斗内顶号/快速重连后未重放开场帧，新客户端不创建战斗对象、丢弃后续所有战斗帧 | `login.go:707-715`、`fightflow.go:1536-1538`；客户端 `fight_protocol.lua.dec:34-42/66-70` | 服务端以为还在打，玩家客户端停在普通场景；单人战斗只能靠 60s 回合超时逐回合推进，最长卡到 10 分钟整场超时 |
| **H-2** | **严重** | 状态 buff 的 `15` 属性行把「增量」当「绝对值」下发（`iHpMax/iMpMax/iAttack/...`） | `fighteffect.go:2815-2840/2898-2909/3060-3063`、`fighttrigger.go:1064-1070`；客户端 `prop_mgr.lua.dec:37-55/126-137` | 固脉等声明 `attr=iHpMax` 的 buff（`skills_data.json` 共 44 条效果条目）挂上后，客户端属性面板上限被写成增量值（实测 320 而非 10320），「气血: 当前/上限」文本错误 |
| **H-3** | 一般 | 上限类状态挂载/到期时只改上限，不同步 `iHpPercent`，到期也不回写上限 | `fighteffect.go:3060-3063`、`fighteffect.go:1646-1656`；客户端 `fighter.lua.dec:123-134` | 头顶血条在 buff 生效/到期时停在旧百分比，直到下一次伤害/治疗才跳变；到期后客户端量程也不复原 |
| **H-4** | 一般 | 同一 tick 内 DOT 与 HOT（或多条 HOT）的 `iHpPercent` 各按「tick 前血量」独立计算，不累计 | `fightturn.go:1650-1691` vs `1723-1756`、`1798-1815`；`fightturn.go:2971-3015` | 同回合同时中毒+回春时，实测下发 7%/12%，落库后真实 11%，头顶血条与权威血量短暂不一致 |
| **H-5** | 一般 | 玄关「同生共死」复活只恢复 `HP`，`iMp` 直接按上限下发，服务端 `e.MP` 未同步 | `xuanguan_mechanics.go:1471-1501` | 客户端显示满蓝，服务端仍是死亡前法力；敌方技能若检查 MP，会与客户端表现不一致（字段语义已确认错位，实际影响依赖敌方 MP 消耗） |
| **H-6** | 一般（疑似） | `FinishFight` 在延迟 4~15s 前捕获旧 session，等待期间顶号/重连则「战斗立即结束」仍投旧连接 | `fightflow.go:1995-2008/2045-2059/2065` | 新连接只收到场景重建，收场帧丢失，客户端战斗 UI/指令队列可能残留；需真机复现窗口 |
| **H-7** | 一般（已修复） | `Active/Finishing/Participants/Enemies/sess.battle` 跨 goroutine 读写未统一加锁 | `fightflow.go`、`fightturn.go`、`fightparty.go`、`login.go` | `-race` 实测确认 `session.battle`、`Turn`、`leaveFightTo` 写 State 三类竞态；已通过 `battleMu`、`atomicTurn`、actor 回场与 `settleWG` 修复，目标战斗集零竞态 |
| **H-8** | 提示 | `hpMaxWithMods/mpMaxWithMods` 只有下限钳制，`int64→int32` 无上限钳制 | `fightflow.go:978-996/999-1015` | 加成超过 `MaxInt32` 时回绕为负，血蓝上限显示异常；当前数值量级安全 |
| **H-9** | 提示 | `castPlan` 在组流组装前就执行了「清谈移除/元清散回血」等副作用，组流失败不回滚 | `fightturn.go:2291-2315` vs `2325-2333` | 配置缺表导致组流失败时，客户端仍显示「清谈」，服务端状态已移除，双端分叉 |
| **H-10** | 提示 | 敌方 `unitMaxHP/unitMaxMP` 不叠加状态层 `iHpMax/iMpMax`，而公式 scope 会叠加 | `fightflow.go:914-918/937-941` vs `1045-1068` | 当前数据无「对敌 iHpMax/iMpMax buff」（扫描 60 条敌方 buff/debuff 无此键），暂不可达；数据扩张后会分叉 |

### 1.3 既有修复的抽样复核（不是本次新问题）

| 历史编号 | 当前代码状态 | 本次复核证据 |
|---|---|---|
| B-1 顶号后 `fs.Sessions` 不重绑 | ✅ 会话已迁移到新连接 | `login.go:711-714`、`fightparty.go:292-306`；`TestRebindSessionMovesBattleFramesToNewConnection` PASS（断言旧连接不再收到、新连接收到） |
| B-2 旧连接 logout 误杀共享回合定时器 | ✅ 有 `owned` 守卫且仅在收场时 kill | `login.go:1386/1435-1437`；`TestLogoutKeepsSharedTurnTimer` / `TestLogoutKillsTimerAfterFightEnded` PASS |
| C-1/C-2 灵兽上限/满血百分比 | ✅ 统一走 `unitMaxHP` | `fightflow.go:900-920/978-996`；`TestUnitMaxHPClampsSummonToModdedMax` PASS |
| C-4 玩家 `MPInfo` 不套上限加成 | ✅ 已套 `unitMaxMP` | `fightflow.go:923-943/1020-1038`；`TestPlayerMPInfoAndApplyPlanUseModdedMax` PASS |
| C-5 `applyPlan` mp 无上限钳制 | ✅ 六个 hp/mp 分支统一 `clampUnit` | `fightturn.go:2971-3015`；同上测试 PASS |
| C-3/M-6 开战 15 帧与伤害帧口径一致 | ✅ `addProps` 走 `HPInfo/MPInfo` | `fightflow.go:1640-1673`；`TestOpenFrameAndDamageFrameSamePercent` PASS |
| C-8 装备/心法 `iHpMax/iMpMax` 只进面板 | ✅ `GearHPMax/GearMPMax` 并入战斗上限 | `fightflow.go:837-864/910-936`；`TestUnitMaxHPDoesNotDoubleCountBattleAttrs` 等 PASS |
| C-9 `FinishFight` 用传入 fs | ✅ 签名已改为 `FinishFight(fs, sess, win)` | `fightflow.go:1897-1910`；`TestFinishFightUsesPassedBattle` PASS |
| M-2 回合帧与 66/6 口径不一致 | ✅ 18/19/16 已改 `broadcastBattleActive` | `fightturn.go:1221-1235`、`fightparty.go:405-412` |
| M-3 `unregisterSession` TOCTOU | ✅ 同锁内比较后删除 | `server.go:472-479`；`TestUnregisterSessionKeepsNewOwner` PASS |
| M-5 无整场超时 | ✅ 10 分钟整场兜底 | `fightflow.go:1544-1555`、`fightturn.go:282-311` |

> 说明：上表只覆盖本次实际核对/运行过的部分；未列出的历史条目不代表未修复，仅代表本次未单独取证。

---

## 2. 逐条问题详情

> 标注约定：**【已确认】** = 代码路径唯一确定，或有本次自跑测试/客户端消费点佐证；**【疑似】** = 代码缺陷成立，但触发条件依赖时序/运行时。

### 2.1 阻断级

#### H-1 【已确认】战斗内顶号/快速重连后未重放开场帧，客户端丢弃后续全部战斗帧

**位置**

- 服务端重登只迁移会话，不重放开场帧：
  - [login.go](file:///e:/封神2/fs2_server/login.go#L707-L715)：`old.battle.rebindSession(...)` + `sess.battle = old.battle`，仅此两步。
  - [fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L1536-L1538)：`sendBattleOpenFrames(fs)` 全仓**唯一调用点**在 `StartPartyFight` 内，重登路径不会调用。
- 客户端只有收到 `60 战斗开始` 才创建战斗对象：
  - `E:\封神2\_offline\exported\game\fight\fight_protocol.lua.dec:34-42`：`if msg[1] == "战斗开始" then ctx.fight_mgr:create_fight() ...`
  - 同文件 `66-70`：`local fight = ctx.fight_mgr:get_current_fight(); if not fight then return end` —— 没有战斗对象时，后续 62/64/15/18/19/16/6 全部被丢弃。

**机制**

1. 玩家在战斗中，旧连接尚未触发 logout（网络闪断、客户端重启、顶号）时，新登录走 `spawnActor`；
2. 此时 `byUID[uid]` 仍是旧 session 且 `old.battle != nil`，代码把新 session 绑定进 `BattleState.Sessions`；
3. 新客户端正常进入普通场景（登录流程），从未收到 `60`，因此 `get_current_fight()` 为空；
4. 服务端后续所有战斗帧都投到了新连接（B-1 的修复生效），但客户端在 `fight_protocol` 入口直接 `return`，**等于没有收到**。

**触发条件**

- 战斗内顶号，或网络断开后旧连接未被服务端判定掉线（established 空闲超时 90s 内）时快速重连；单人/组队均可能。

**影响范围**

- 该玩家完全无法操作（客户端不在战斗态，点击不会发 325）；
- 单人战斗：服务端每回合等 30~60s 超时才推进，最终由 10 分钟整场超时兜底；
- 组队战斗：其他玩家每回合都要等该玩家超时，体验严重劣化；
- 与 B-1 的区别：B-1 修的是「帧投错连接」，H-1 是「帧投对了但客户端没有战斗容器」。

**修复建议**

在 `rebindSession` 成功后（`login.go:711-715`），对新 session **单独重放一次战斗快照**，至少包含：

1. `60` 开战（formation/scene 取 BattleState 当前值）；
2. 全部 `62`（英雄/敌人/灵兽）、`64`（法宝）；
3. 全部单位 `15 iHpMax/iHp/iHpPercent/iMpMax/iMp/iMpPercent`；
4. 该玩家的 `67/70/66` 与 `6`；
5. 当前回合 `18,N` / `19` / `16,60`。

或者在重登时强制结束该玩家的战斗（视产品口径），但必须保证客户端状态与服务端一致。

**证据**

- 服务端唯一调用点检索：`grep "sendBattleOpenFrames"` → 定义处 + `fightflow.go:1538` 一处调用；
- 客户端 `fight_protocol.lua.dec:34-42` 与 `66-70` 原文（见上）。

---

### 2.2 严重级

#### H-2 【已确认】状态 buff 的 `15` 属性行把「增量」当「绝对值」下发

**位置**

- 增量来源：[fighteffect.go](file:///e:/封神2/fs2_server/fighteffect.go#L2815-L2840)（`attrValue` 由 `value_formula/value/value_by_grade` 求值，固脉公式 `(iQiangfeng+340)*0.5` 得到的是「增加量」）。
- 写进状态：[fighteffect.go](file:///e:/封神2/fs2_server/fighteffect.go#L2898-L2909)（`attrs[av] = int32(attrValue * curLayers)`）。
- 原样下发：[fighteffect.go](file:///e:/封神2/fs2_server/fighteffect.go#L3060-L3063)（`for k, v := range attrs { PercentRow{Prop: k, Value: v} }`）。
- 同类路径：[fighttrigger.go](file:///e:/封神2/fs2_server/fighttrigger.go#L1064-L1070)（注释写「绝对值行」，实际 `Value` 是 `v*0.2` 的增量）。

**客户端语义**

- `E:\封神2\_offline\exported\game\character\prop_mgr.lua.dec:37-55`：`set_batch` 对每个键调用 `_set`。
- 同文件 `126-137`：`_set` 直接 `self._prop_set[k] = v`，是**绝对值赋值**，不是累加。
- `E:\封神2\_offline\exported\game\fight\action\special\action_check_prop.lua.dec:37-39`：`15 属性` 最终走 `set_fighter_prop -> set_batch`。

**实测**

本次临时测试 `TestTmpAuditBuffAttrEmitsDeltaAsAbsolute`（已删除）输出：

```
固脉下发 iHpMax=320；目标基础上限=10000，按客户端绝对赋值语义应下发 10320
```

**触发条件**

任何 `attr: iHpMax / iMpMax / iAttack / iSpeed / ...` 的 buff/debuff 生效时都会触发。`skills_data.json` 中含 `iHpMax` 的状态共 **44** 条（固脉 1231201-1231204、凝血、魔相、殷厚、灵魂颤抖等）。

**影响范围**

- 客户端战斗属性面板：`iHpMax/iMpMax` 决定血/蓝条**量程**与「气血: 当前/上限」文本（`fight_prop_wnd.lua.dec:11-23/95-120`）；
- 以固脉为例，面板会被写成「气血: 12000/320」这类明显错误值；
- 头顶血条只监听 `iHpPercent`（`fighter.lua.dec:123-134`），因此**头顶条暂不受本条影响**，但属性面板/上限提示已失真；
- `iAttack` 等属性同样会被客户端写成增量值，属性面板显示错误（战斗结算仍用服务端属性，不受影响）。

**修复建议**

1. 对「上限类」属性（`iHpMax/iMpMax`）不要直接下发增量，改为下发**权威绝对值**：
   - 在 `applyState` 之后用 `fs.unitMaxHP(fid)` / `fs.unitMaxMP(fid)` 计算新上限；
   - 同时补一条 `iHpPercent/iMpPercent`（用当前 HP/MP 与新上限计算），见 H-3；
2. 对普通属性（`iAttack/iSpeed/...`）下发 `基础值 + StateAttrMods` 的绝对值，或与客户端约定新增「增量属性」通道，二者只能选一；
3. 状态到期时同样补发还原后的绝对值。

---

### 2.3 一般级

#### H-3 【已确认】上限类状态挂载/到期时不同步 `iHpPercent`，到期也不回写上限

**位置**

- 挂状态：`15` 只遍历 `attrs`（H-2），没有 `iHpPercent`；只有 `heal_on_apply` 分支才会通过 `emitHeal` 补百分比（`fighteffect.go:2991-2995`）。
- 到期：[fighteffect.go](file:///e:/封神2/fs2_server/fighteffect.go#L1646-L1656) 的 `removeStateRows` 只发 `51` 清状态行，不发 `iHpMax/iMpMax` 还原值，也不发 `iHpPercent`。
- 客户端头顶条：`fighter.lua.dec:123-134` 只监听 `iHpPercent_change` -> `set_hp`。

**机制**

- 固脉等纯 `iHpMax` buff 没有 `heal_on_apply`：上限从 10000→10320，当前 HP 仍 10000，真实百分比应从 100% 降到约 97%，但服务端没有下发 `iHpPercent`，客户端仍显示 100%；
- 5 回合后状态到期，服务端上限回到 10000，但客户端仍保留 buff 期间的量程/百分比，直到下一次伤害或治疗才被动纠正。

**影响范围**

所有改变上限但不带即时治疗的 buff（固脉、凝血、魔相、殷厚、灵魂颤抖等），以及同类 MP 上限状态；表现为头顶条「慢半拍」或属性面板量程不复原。

**修复建议**

在状态挂载和到期两处统一补发：

```
15,<fid>,iHpMax,<unitMaxHP(fid)>
15,<fid>,iHpPercent,<battlePct(HPInfo(fid), unitMaxHP(fid))>
```

MP 同理。

---

#### H-4 【已确认】同一 tick 内 DOT 与 HOT 的百分比不累计，与落库后的最终血量不一致

**位置**

- 回血分支：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L1650-L1691) 用 `hp`（tick 前血量）计算 `remain`，没有读取 `acc`。
- 掉血分支：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L1723-L1756) 使用 `acc[lt.Target]` 累计同目标多条 DOT，口径正确。
- 下发：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L1798-L1815) 把各自算好的 `it.pct` 原样放进同一动作组。
- 落库：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L2971-L3015) 按行顺序 `clampUnit` 应用，最终 HP 是累计后的值。

**实测**

本次临时测试 `TestTmpAuditLingerDotHotPercentMismatch`（已删除）输出：

```
审计夹具: startHP=1000 maxHP=12800 落库后HP=1377 最终百分比=11
下发 iHpPercent=7（与落库后真值 11 不一致）
下发 iHpPercent=12（与落库后真值 11 不一致）
```

**触发条件**

同一单位在同一 tick 同时存在 DOT（中毒/灼烧等）与 HOT（回春/雨泽咒等），或多条 HOT 同跳。

**影响范围**

客户端按最后一条 `iHpPercent` 显示头顶条，与权威 HP 相差一个 DOT/HOT 的量；下一条伤害帧会纠正，但玩家会看到一次跳变。

**修复建议**

在 `tickLingers` 中对同一 `Target` 维护累计 `hpDelta`（类似现有 `acc`），回血分支也使用 `hp + acc[target] + 本跳值` 计算 `remain`；或统一改为「先算最终 HP，再按最终 HP 生成唯一一条百分比」。

---

#### H-5 【已确认字段语义 / 疑似实际影响】玄关「同生共死」复活只回 HP，MP 直接按上限下发

**位置**

- [xuanguan_mechanics.go](file:///e:/封神2/fs2_server/xuanguan_mechanics.go#L1471-L1501)：
  - `e.HP = e.MaxHP`、`e.DeathTurn = 0`；
  - **没有** `e.MP = e.MaxMP`；
  - 下发 `15 iMp = e.MaxMP`、`15 iMpPercent = 100`。

**影响**

客户端看到满蓝，服务端 `e.MP` 仍是死亡前的值。若该敌人后续技能会检查 MP（`MPInfo`），会出现「客户端有蓝但服务端判不够」的差异；即使不检查，属性面板/头顶蓝条也与权威值不符。

**修复建议**

复活时同步 `e.MP = e.MaxMP`，或按设计口径先记录复活后的真实 MP，再据此下发 `iMp/iMpPercent`。

---

#### H-6 【疑似】收场延迟窗口内重连，收场帧仍投旧连接

**位置**

- [fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L1995-L2008)：收场时 `ps := s.lookupSession(uid)`，把 `ps` 存进 `frames`；
- 同文件 `2045-2059`：延迟 4~15s 后 `s.sendPacket(f.sess, "战斗立即结束")`；
- 同文件 `2065`：随后的 `leaveFightTo` 才重新 `lookupSession`。

**机制**

延迟等待期间若发生顶号/重连，`f.sess` 仍是旧连接，`战斗立即结束` 写进死连接；新连接要等到 `leaveFightTo -> reenterScene` 才收到 28/284/290 等场景包。客户端可能已经回场，但战斗 UI/指令队列未被「战斗立即结束」清理。

**证据**

代码路径唯一；触发窗口取决于 `FinishDelay`（默认 4s + 每组 1s，封顶 15s），需要真机在收场动画期间顶号验证。

**修复建议**

发送收场帧前重新 `lookupSession`，取最新连接；或把收场消息投递到 actor 队列，由 actor 自己决定当前连接。

---

#### H-7 【疑似】战斗共享状态跨 goroutine 读写未统一加锁

**位置/机制**

- `Active/Finishing` 是普通 `bool`：
  - 写：[fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L1897-L1904)（`FinishFight`）；
  - 读：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L435-L441)、`fightflow.go:1827-1837`、各定时器回调。
- `Participants`：
  - 写：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L614-L632)（`exitPlayerFromFight` 持 `TurnMu`）；
  - 读：[fightparty.go](file:///e:/封神2/fs2_server/fightparty.go#L186-L215)（`playerUIDs`）、`fightparty.go:138-159`（`aliveHeroes`），均无锁。
- `Enemies`：
  - 追加：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L873-L875)（死亡分裂）；
  - 遍历：[fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L962-L966)（`HPInfo`）等。
- `sess.battle` 是普通指针：`login.go:713/1438` 与各 handler 读写无同步。

**说明**

本次无法运行 `go test -race`（环境无 gcc，见 §4），因此没有运行时竞态报告；上述按 Go 内存模型属于 data race 风险，实际后果取决于调度。建议统一为「战斗状态单属主 goroutine」或给上述字段加锁/原子化。

---

### 2.4 提示级

#### H-8 【已确认】`hpMaxWithMods/mpMaxWithMods` 无上限钳制

**位置**：[fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L978-L996)、[fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L999-L1015)。

**机制**：`n := int64(base) + d; if n < 0 { n = 0 }; return int32(n)`，没有 `n > math.MaxInt32` 的钳制。当前 `iHpMax` 加成量级（几万）安全，但数据扩张后 `int32` 截断会回绕为负。

**建议**：复用 `clampInt32(n)`。

#### H-9 【已确认】`castPlan` 组流失败不回溯前置副作用

**位置**：[fightturn.go](file:///e:/封神2/fs2_server/fightturn.go#L2291-L2315)（清谈移除、元清散回血行）发生在 `2325` 的 `compose` 之前；`2326-2333` 失败只 `return false`。

**影响**：配置缺 `client_skill/fight_status` 导致组流失败时，服务端已移除「清谈」状态并发不出 `51`，客户端仍显示状态；元清散回血行未落库（无实际血量变化），但行已追加到计划里被丢弃。

**建议**：把前置副作用延后到组流成功后，或失败时显式回滚。

#### H-10 【已确认但暂不可达】敌方上限不叠加状态层 `iHpMax/iMpMax`

**位置**：[fightflow.go](file:///e:/封神2/fs2_server/fightflow.go#L914-L918) / `937-941` 直接返回 `e.MaxHP/e.MaxMP`；而 `Attrs()`（`fightflow.go:1045-1068`）会把 `StateAttrMods` 叠加进公式 scope。

**现状**：本次用 PowerShell 扫描 `skills_data.json`，敌方目标（`target.side == "enemy"`）的 buff/debuff 共 60 条，**没有** `iHpMax/iMpMax` 键；玄关机制配置也没有。因此当前数据不可达，仅作为后续数据扩张的风险提示。

---

## 3. 分类汇总

### 3.1 已确认问题

| 编号 | 确认依据 |
|---|---|
| H-1 | 服务端唯一调用点 + 客户端 `fight_protocol.lua.dec` 原文 |
| H-2 | 代码路径 + 客户端 `prop_mgr/action_check_prop` 原文 + 临时测试实测 320 vs 10320 |
| H-3 | 代码路径 + 客户端 `fighter.lua.dec` 只监听 `iHpPercent` |
| H-4 | 临时测试实测 7%/12% vs 落库 11% |
| H-5 | 代码路径（只写 HP、不写 MP） |
| H-8/H-9/H-10 | 代码路径（H-10 另经数据扫描确认暂不可达） |

### 3.2 疑似问题（需要客户端或运行时验证）

| 编号 | 待验证点 |
|---|---|
| H-5 | 敌方技能是否真实检查 MP；若不检查，仅是显示问题 |
| H-6 | 收场 4~15s 窗口内顶号/重连的真机表现（战斗 UI 是否残留） |
| H-7 | 已由 `-race` 实测确认并修复；全量 race 因玄关阵容构建超时，未作为门禁 |

### 3.3 未发现问题但值得注意的点

1. **推送对象隔离是干净的**：67/70/66/6 均按 owner 单发（`fightflow.go:1719-1778`），15/62/64/20/动作帧为公共事件，未发现跨玩家串台。
2. **会话投递有双重保护**：`sendBattleTo` 命中 `fs.Sessions` 后仍检查 `sess.closed`，关闭则回落 `lookupSession`（`fightparty.go:372-389`）；`unregisterSession` 同锁比较删除（`server.go:472-479`）。
3. **开战 15 帧覆盖完整**：玩家、敌人、灵兽均调用 `addProps`，上限走 `HPInfo/MPInfo -> unitMaxHP/unitMaxMP`（`fightflow.go:1638-1701`）。
4. **数值钳制口径统一**：`clampUnit`（`fightturn.go:2955-2964`）覆盖玩家/灵兽/敌人六个 hp/mp 分支；`battlePct`（`fightflow.go:884-895`）统一四舍五入 + 0..100 + int64 中间量。
5. **收场按人结算**：`FinishFight` 的 `frames` 按 `playerUIDs` 逐人回场，`leaveFightTo` 重新查会话，队友不会漏收（`fightflow.go:1964-2009`）。
6. **战斗内 `item/catch` 仍是空实现**（`fighthandler.go:234-266`），不会产生 HP/MP 推送；这是功能缺口，不在本次「推送正确性」缺陷范围内。

---

## 4. 审查方法

### 4.1 查看过的服务端文件

- 推送/会话：`fightparty.go`、`fightflow.go`、`login.go`、`server.go`、`actor.go`、`scene_transport.go`
- 回合/结算：`fightturn.go`、`fighthandler.go`、`fightcomposer.go`、`fighttrigger.go`
- 效果/属性：`fighteffect.go`、`fightjl133.go`、`summon_switch.go`、`xuanguan_mechanics.go`、`entergame.go`
- 协议编解码：`proto/wire.go`、`fightdecoder.go`
- 测试：`fightflow_internal_test.go`、`fightturn_internal_test.go`、`charge_internal_test.go`、`fight_session_rebind_internal_test.go`、`fight_hpmp_caliber_internal_test.go`、`fight_pct_caliber_internal_test.go`、`fightbroadcast_internal_test.go`、`fightfinal_internal_test.go`、`xk_hl121_123_test.go` 等

### 4.2 查看过的客户端文件（仅核对字段语义）

- `_offline/exported/game/fight/fight_protocol.lua.dec`（60 创建战斗对象、无对象时丢弃后续命令）
- `_offline/exported/game/fight/scene/fighter.lua.dec`（头顶条只监听 `iHpPercent/iMpPercent`）
- `_offline/exported/game/character/prop_mgr.lua.dec`（`set_batch/_set` 为绝对值赋值）
- `_offline/exported/game/fight/action/special/action_check_prop.lua.dec`（`15 属性` -> `set_fighter_prop`）
- `_offline/exported/game/fight/ui/fight_prop_wnd.lua.dec`（`iHpMax/iMpMax` 用作血蓝条量程与提示文本）

### 4.3 运行过的命令与结果

| 命令 | 结果 |
|---|---|
| `go version` | `go1.27.0 windows/amd64` |
| `go vet ./...` | 退出码 0，无输出（通过） |
| `go test . -run "Test(UnitMaxHP|PlayerMPInfo|OpenFrame|RebindSession|LogoutKeeps|LogoutKills|SendBattleTo|MPInfoSummon|TickLingers|AttackPercent|JL133HpMax|Party|Escape|DrawDone|NextTurn|EnemyDeathTurn|SettleTurnFullTail)" -count=1 -v` | 全部 PASS，`ok fs2server 20.610s` |
| `go test . -run "TestFinishFightUsesPassedBattle" -count=1 -v` | PASS |
| `go test . -run "TestTmpAudit" -count=1 -v`（本次临时测试，已删除） | 2 例 PASS，输出见 H-2/H-4 |
| `go test -race . -run ...` | 初跑失败（无 gcc）；已用 MSYS2 安装 `mingw-w64-x86_64-gcc 16.2.0`，修复后目标战斗集 `ok 253.398s`、0 条 `WARNING: DATA RACE` |
| PowerShell `ConvertFrom-Json` 扫描 `embed/data/skills_data.json` | 含 `iHpMax` 状态 44 条；敌方目标 buff/debuff 60 条，无 `iHpMax/iMpMax` |
| `go test . -list ".*"` | 用于定位既有回归测试名称 |

### 4.4 方法局限

- 未做客户端全量审计，只核对了与 HP/MP 字段直接相关的 5 个脚本；
- gcc 已安装，`-race` 可执行；全量 `-race` 因玄关阵容构建在插桩下超过 10 分钟超时，改用目标战斗集取证；
- 未在真机上复现 H-1/H-6，但 H-1 的客户端入口逻辑与 H-6 的时序窗口均可由代码唯一确定；
- 审核阶段未修改产品代码；后续修复阶段改动见 §6，临时测试/日志文件已删除。

---

## 5. 交付前清理

- 审核阶段为只读；临时测试文件 `zz_tmp_audit_hpmp_internal_test.go` 已删除。
- 后续「修复」阶段已修改产品代码，改动清单与验证结果见 §6；`git status` 中其余既有改动来自此前的工作区状态。
- 本目录下的 `docs/combat_rpc_hpmp_fix_report.md`、`combat_rpc_hpmp_audit_verification.md`、`combat_rpc_hpmp_fix_reaudit.md` 为历史文档，本次仅引用其定位信息，不作为证据。

---

## 6. 修复记录（2026-12-09）

| 编号 | 状态 | 改动要点 | 回归测试 |
|---|---|---|---|
| H-1 | ✅ 已修复 | `sendBattleOpenFrames(fs, only)` 支持按 uid 重放；`login.go` 在 `sendEnterGame` 后对 `sess.battle` 重放完整快照（60/62/64/15/67/70/66/6/18/19/16）；92 也支持单发 | `TestPartyStartReplayOnlyTarget` |
| H-2 | ✅ 已修复（上限类） | `applyState` 统一经 `emitStateAttrRows` 下发；`iHpMax/iMpMax` 改为权威绝对值并补 `iHpPercent/iMpPercent`；非上限属性保持原增量口径 | `TestHLGumaiHpMax` |
| H-3 | ✅ 已修复 | `removeStateRows` 记录被移除状态的 `Attrs`，删除后回写仍生效的权威上限与百分比 | `TestHLGumaiHpMax`（到期段） |
| H-4 | ✅ 已修复 | `tickLingers` 用 `hpAcc/mpAcc` 累计同 tick 的 DOT/HOT/回蓝，百分比按累计后血量计算 | `TestTickLingersDotHotPercentCumulative` |
| H-5 | ✅ 已修复 | 玄关同生共死复活同时 `e.MP = e.MaxMP`，与下发的满蓝一致 | `TestTwinReviveUses40AtBoutEnd` |
| H-6 | ✅ 已修复 | 收场延迟帧优先 `lookupSession`，其次 `fs.sessionOf`，最后回退收场时捕获的 session | 既有收场/逃跑测试 |
| H-7 | ✅ 已修复 | ① `session.battle` 增加 `battleMu` + `getBattle/setBattle`，生产访问全部收敛；② `BattleState.Turn` 改为 `atomicTurn`（`Load/Store/Add`）；③ `leaveFightTo` 改为投递 `reenterSceneMsg`，由 actor 写 `SceneID/PosX/PosY`（同值不重复写；无 actor 的测试环境保留同步回退）；④ 新增 `settleWG`，`killTurnTimer` 等待在途结算，测试读取 HP 与结算写入形成 happens-before | `-race` 下原 5 个失败用例全部通过；目标战斗集 253.398s 无 `WARNING: DATA RACE` |
| H-8 | ✅ 已修复 | `hpMaxWithMods/mpMaxWithMods` 改用 `clampInt32` | 全量根包测试 |
| H-9 | ✅ 已修复 | 「清谈」只先登记 51 行，组流成功后真正 `RemoveState`；失败不再提前改状态 | 全量根包测试 |
| H-10 | ✅ 已修复 | 敌方 `unitMaxHP/unitMaxMP` 改为 `hpMaxWithMods/mpMaxWithMods` | 全量根包测试 |

**修复后验证**

```powershell
go build .        # 通过
go vet .          # 通过
go test . -count=1
# ok  fs2server  171.6s

$env:PATH = 'C:\msys64\mingw64\bin;' + $env:PATH
$env:CGO_ENABLED = '1'
go test -race . -timeout 8m -run "Test(Party|Escape|SettleTurn|TickLingers|DrawDone|NextTurn|FinishFight|TwinRevive|FightStart|FightTurn|EnemyTurn|Charge|Rebind|Logout|OpenFrame)" -count=1
# ok  fs2server  253.398s（0 条 WARNING: DATA RACE）
```

> **竞态环境**：已通过 MSYS2 安装 `mingw-w64-x86_64-gcc 16.2.0`，`CGO_ENABLED=1 go test -race` 可正常运行。修复前目标战斗集稳定复现 H-7 三类竞态；修复后同一集合全部通过、零竞态报告。全量 `go test -race .` 会因玄关阵容构建在竞态插桩下超过 10 分钟测试超时，未作为门禁。
>
> `go build ./...` 当前会被工作区中并发开发的 `handlers/` 未完成改动阻塞（`claimShajieFirstBlood` / `shajie_stage.go` 未定义符号），与本次修复无关；根包 `go test .` 已完整通过。
>
> H-2 的修复范围说明：客户端只有 `iHpMax/iMpMax` 被确认用作战斗属性面板量程的绝对值；`iAttack/iDefence` 等非上限属性本次保持原增量行口径，避免改变未确认的客户端消费逻辑。
