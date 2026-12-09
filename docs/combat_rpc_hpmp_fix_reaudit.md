# 封神2 战斗服务端修复复审报告：战斗 RPC 推送 与 头顶 HP/MP 显示

- **复审对象**：`E:\封神2\fs2_server`（Go module `fs2server`）
- **复审基线**：`docs/combat_rpc_hpmp_audit.md`（阶段 1 审核报告，23 条 finding：阻断 2 / 严重 10 / 一般 6 / 提示 5）
- **复审目的**：逐条独立复核这 23 条在「修复后代码」中的实际修复效果
- **复审性质**：**第一轮只读**。第一轮未修改 `fs2_server` 下任何已跟踪产品代码，第一轮自建的临时验证测试 `zz_tmp_reaudit_internal_test.go`（12 例）已在交付前删除（见 §6.2）。**第二轮（2026-12-09）经用户授权后已修改产品代码**，改动清单与依据见 §7
- **复审日期**：2026-12-09
- **证据口径**：**不采信**修复方自带的 `docs/combat_rpc_hpmp_fix_report.md`、`docs/combat_rpc_hpmp_audit_verification.md` 及其新增测试文件作为「已修复」的证据。这两份文档仅用于定位「改了什么」；每条结论一律以**回原文逐行复核** + **本次复审自跑测试的实测输出**为准
- **关联文档**：属性加成「面板 vs 战斗」一致性专项（A-1…A-14，共 14 条）见 `docs/attr_bonus_panel_vs_battle_audit.md`，**不在本次复审范围**（见 §5）

---

## 1. 结论摘要

### 1.1 总体判定

**23 条 finding：已修复 20 条，部分修复 1 条，未修复 2 条（第一轮复审口径；第二轮已把 N-1 / N-5 修完、N-4 结论更正，见下方）。** 两条阻断级（B-1 / B-2）与全部 10 条严重级（C-1…C-10）均已闭环；13 项可实测的断言在本次复审自写的临时测试中**全部通过**。未修复的 2 条（N-4 / N-5）都属提示级，修复方在实施说明中即已明确不处理。

> **2026-12-09 第二轮修复已完成**：残留的 N-1（部分修复）与 N-5 已全部修完，N-4 经客户端核对后**结论更正为「不得裁剪」**；属性加成专项 A-1 / A-2 已由并发开发会话实现并经本方独立验证。**另有一条 R-3 在复核后被判定为误判、改动已全部撤回**（§7.4）。详见 **§7 残留修复记录**。

四条关键结论：

1. **两条阻断级缺陷是真实闭环，不是绕过症状。** 顶号重登后战斗会话被正确迁移到新连接（实测：旧会话收到 **0 字节**、新会话收到 **8 字节**）；旧连接迟到的 logout 不再误杀共享战斗的回合超时（`login.go:1386` 的 `owned` 判定 + `login.go:1435` 的条件化 `killTurnTimer`）。
2. **血蓝上限已收敛为「单一真值源」。** 新增 `BattleState.unitMaxHP`（`fightflow.go:879`）/ `unitMaxMP`（`fightflow.go:902`）作为「某单位血/蓝上限」的唯一入口，`HPInfo` / `MPInfo` / `applyPlan` / 开战 15 帧 / 玄关百分比**全部改走它**。实测：灵兽满血 `iHpPercent` 从 **23% 恢复到 100%**；玩家 `MPInfo` 上限从 500 变为 **700**（含 `iMpMax` 状态加成）。
3. **面板 vs 战斗的上限口径已统一（口径 A）。** 装备/心法的 `iHpMax` / `iMpMax` 通过独立字段 `GearHPMax` / `GearMPMax` 进入战斗上限，实测**面板 12001 / 801 与战斗内 12001 / 801 完全一致**，且**不污染存档基础值**（收场写回仍用 `MaxHP` / `MaxMP`）。
4. **仍有 2 项残留**：① N-1 的 int32 百分比乘法在**审计原文未点名的另外 4 处**仍未改（`fightflow.go:1627` / `:1637`、`fighttrigger.go:962` / `:972`）；② N-4 的 4 个死 prop 仍照发（修复方明示不裁剪）。

### 1.2 逐条状态总表

| 编号 | 级别 | 标题（简） | 复审状态 | 关键证据 |
|---|---|---|---|---|
| **B-1** | 阻断 | 重登后 `fs.Sessions` 不重绑 | ✅ **已修复** | `login.go:712-713` + `fightparty.go:372-389`；实测旧会话 0 字节 / 新会话 8 字节 |
| **B-2** | 阻断 | 旧连接 logout 无 `owned` 守卫就 `killTurnTimer` | ✅ **已修复** | `login.go:1386`（`owned` 判定）、`login.go:1435-1437`（条件化调用） |
| **C-1** | 严重 | 灵兽血量钳制用裸 `s.MaxHP` | ✅ **已修复** | `fightturn.go:2954` `clampUnit` + `:2970` `applyPlan`；实测回满后 `su.HP=42106` |
| **C-2** | 严重 | 满血灵兽 `iHpPercent` 到不了 100 | ✅ **已修复** | 同 C-1 根因；实测满血灵兽 `iHpPercent=100` |
| **C-3** | 严重 | 开战 15 帧裸上限 vs 受伤后叠加上限（血条跳变） | ✅ **已修复** | `fightflow.go:1619` `addProps` 改走 `HPInfo/MPInfo`；**实测抓帧**：含 `15,301,iHpPercent,23`、不含 `15,301,iHpPercent,100` |
| **C-4** | 严重 | `MPInfo` 玩家分支不套 `mpMaxWithMods` | ✅ **已修复** | `fightflow.go:902-918`；实测 `maxMP=700` |
| **C-5** | 严重 | `applyPlan` 的 `"mp"` 分支无上限钳制 | ✅ **已修复** | `fightturn.go:2970-3013`；实测 玩家 700 / 灵兽 800 / 敌人 100 |
| **C-6** | 严重 | Linger 回蓝行值与百分比口径分裂 + `maxMP` 无 `>0` 守卫 | ✅ **已修复** | `fightturn.go:1634-1646`；实测行值 **900**（有效增量，非未钳位 2000）、`maxMP=0` 场景不 panic |
| **C-7** | 严重 | 玄关 MP 行不生成 `15 iMpPercent` | ✅ **已修复** | `xuanguan_mechanics.go:1392-1414`；实测抓到 `15,100001,iMpPercent,0` |
| **C-8** | 严重 | 装备/心法 `iHpMax/iMpMax` 只进面板不进战斗 | ✅ **已修复**（口径 A） | `fightflow.go:837-861` `GearHPMaxBonus/GearMPMaxBonus` + `:891` / `:914`；实测面板 = 战斗 = 12001 / 801 |
| **C-9** | 严重 | `FinishFight` 取 `sess.battle` 而非传入 `fs` | ✅ **已修复** | `fightflow.go:1876-1889`（签名改为 `FinishFight(fs, sess, win)`，首行 `fs.stopBattleTimer()` + `unregisterBattle`） |
| **C-10** | 严重 | `StartPartyFight` 无「已在战斗中」守卫 | ✅ **已修复** | `fightflow.go:1387-1401` 双重守卫 + `server.go:420-455` `IsInBattle/registerBattle/unregisterBattle` |
| **M-1** | 一般 | 重登后 325/324 静默丢弃但活跃分母仍算它 | ✅ **已修复** | `login.go:713` 回填 `sess.battle`；`fightparty.go:245-265` `activeParticipantUIDs` 增加 `sess.closed.Load()` 判据 |
| **M-2** | 一般 | `beginNextTurn` 内 66/6 与 18/19/16 口径不一致 | ✅ **已修复** | `fightturn.go:1225-1227` 改 `broadcastBattleActive`（`fightparty.go:405`）；实测活跃会话收到 `18,1`、掉线会话收到空 |
| **M-3** | 一般 | `unregisterSession` TOCTOU | ✅ **已修复** | `server.go:472-479` 同锁内比较 `s.byUID[uid] != sess` 再 delete |
| **M-4** | 一般 | 收场帧优先取陈旧的 `fs.Sessions[uid]` | ✅ **已修复** | `fightflow.go:1977-1979` 改 `lookupSession(uid)` 优先、`fs.sessionOf(uid)` 兜底 |
| **M-5** | 一般 | 无整场战斗超时兜底 | ✅ **已修复** | `fightturn.go:284-311` `fightMaxDurationDefault/armBattleTimer/stopBattleTimer` + `server.go:112` `FightMaxDuration`；实测日志可见「整场超时强制收场」 |
| **M-6** | 一般 | 开战 15 帧 MP 推裸值；`fp.MP` 不随 mods 重算 | ✅ **已修复** | `fightflow.go:1496-1502` `fp.HP = unitMaxHP` / `fp.MP = unitMaxMP`；`:1619` `addProps` 走 `HPInfo/MPInfo` |
| **N-1** | 提示 | 百分比运算使用 int32 | ✅ **已修复**（第二轮） | 原文两处 + 同类 4 处共 6 处全部收敛到 `battlePct`（§7.1）；残留判据见 §4.1 |
| **N-2** | 提示 | 玄关「同生共死」复活的百分比口径 | ✅ **已修复** | `xuanguan_mechanics.go:1464-1470` 改按权威 `e.HP` 计算（原用 `twinPending` 的 gain） |
| **N-3** | 提示 | int32 转换无钳位 / 导入无范围校验 | ✅ **已修复** | `fightflow.go:1441-1442` `clampInt32`（定义 `:866`）+ `migrate.go:274` `clampUint32` |
| **N-4** | 提示 | `iHp/iMp/iHpMax/iMpMax` 客户端无监听（死通道） | ⚠️ **结论更正：不得裁剪**（第二轮） | 客户端**战斗内属性面板/技能面板真实消费**这 4 个 prop（`fight/ui/fight_prop_wnd.lua.dec` 等）；原「死通道」结论只对头顶血条成立，见 §4.2 / §7.3 |
| **N-5** | 提示 | `remain*100/maxHP` 向零截断 | ✅ **已修复**（第二轮） | 全仓 23 处百分比计算收敛到 `battlePct`（四舍五入 + 钳 0..100），见 §7.2 |

### 1.3 复审新发现（不在原 23 条内）

| 编号 | 级别 | 标题 | 说明 |
|---|---|---|---|
| **R-1** | 提示 | N-1 同类残留：4 处 int32 百分比乘法 | 审计原文只点了 `fightturn.go` 与 `xuanguan_mechanics.go` 两处；实际还有 4 处同型写法未改，见 §4.1 |
| **R-2** | 提示 | 死 prop 仍每帧下发 | **已作废**：客户端战斗属性面板真实消费这 4 个 prop（§4.2 / §7.3），不得裁剪 |
| **R-3** | ~~严重~~ → **作废** | 灵兽入场未按叠加上限满血 → 开局 24% 血条 | **误判，已撤回**：复核证明面板（406）与战斗 `unitMaxHP` **同源**，24% 是既定口径（`summon_payload.go:44`）而非错位，仓库内两个既有测试亦锁定该口径。**连带更正**：R-3 初稿称「原审核 C-2 的推理不成立」—— 该评价本身是错的，C-2 的结论与推理均成立（复审实测满血灵兽 `iHpPercent=100`）。见 §7.4 |

---

## 2. 复审方法与证据说明

### 2.1 三层证据口径

| 层级 | 手段 | 用途 |
|---|---|---|
| L1 | **回原文逐行复核**：对每条 finding 的原始代码位置与修复位置，行号 + 语义双查 | 判断「改没改」「改得对不对」 |
| L2 | **本次复审自写临时测试**：`zz_tmp_reaudit_internal_test.go`（12 例，本次审核自建，交付前删除） | 对 13 条可实测断言做**独立**验证，输出即证据 |
| L3 | 修复方自带的 `fight_session_rebind_internal_test.go` / `fight_hpmp_caliber_internal_test.go` / `fight_entry_guard_internal_test.go` / `attr_panel_battle_parity_internal_test.go` | **仅作参考，不作依据**；本次复审的测试全部独立重写夹具与断言 |

**明确不采信**：`docs/combat_rpc_hpmp_fix_report.md`、`docs/combat_rpc_hpmp_audit_verification.md`。二者对 P0~P3 的「已实施」声明、以及「全量 go test 仅 2 例并发新增失败」的声明，均以本方实测为准（见 §2.5）。

### 2.2 自建验证测试清单

| 测试函数 | 覆盖 finding | 验证方式 |
|---|---|---|
| `TestReauditC1SummonClampUsesModdedMax` | C-1 | 夹具：灵兽裸 `MaxHP=10000` + `SummonAttrMods[iHpMax]=32106`；`applyPlan` 回满后断言权威血量 |
| `TestReauditC2FullHealthSummonPercentIs100` | C-2 | 满血后 `hpPercentAfter` 必须为 100 |
| `TestReauditC3OpenFrameWireUsesModdedMax` | C-3 | **端到端抓帧**：假 `net.Conn` 捕获 `sendBattleOpenFrames` 的真实下行字节，用 `proto.DecodeChunkErr` 解码后断言 15 帧内容 |
| `TestReauditC4PlayerMPInfoUsesModdedMax` | C-4 | 状态层 `iMpMax=200` 时 `MPInfo` 上限须为 700 |
| `TestReauditC5MPUpperClampAllKinds` | C-5 | 玩家 / 灵兽 / 敌人三类单位各施加上限回蓝，断言不越界 |
| `TestReauditC6LingerMPUsesEffectiveDelta` | C-6 | 构造 `LingerTick{RestoreMP:true, Formula:"2000"}`，公式值 2000 > 可加 900，断言行值为 **900** |
| `TestReauditC6LingerMPZeroMaxNoPanic` | C-6 | `MaxMP=0` 场景断言不 panic（复现旧代码的除零点） |
| `TestReauditC7ManaBurnEmitsMpPercent` | C-7 | 复用仓库既有 `captureSession` 夹具跑玄关「法力燃烧」一回合，断言抓到 15 `iMpPercent` 行 |
| `TestReauditC8PanelBattleParity` | C-8 | 心法「紫薇」造夹具，断言「面板上限 == 战斗内上限」且存档基础值未被污染 |
| `TestReauditN1ResidualInt32PercentOverflow` | N-1 残留 | 复现 `fightflow.go:1627` 的 int32 表达式，证明溢出路径 |
| `TestReauditB1RebindDeliversToNewSession` | B-1 | 顶号重绑后 `sendBattleTo` 必须投递到新会话、不得投递到已关闭的旧会话 |
| `TestReauditM2BroadcastActiveExcludesClosedSession` | M-2 | `broadcastBattleActive` 不得发给 `closed` 会话 |

### 2.3 实测输出（原文）

```
$ go test . -run 'TestReaudit' -v

=== RUN   TestReauditC1SummonClampUsesModdedMax
    REAUDIT C-1 HPInfo = hp=10000 maxHP=42106 (裸 MaxHP=10000)
    REAUDIT C-1 applyPlan 回满后 su.HP=42106
--- PASS: TestReauditC1SummonClampUsesModdedMax (0.00s)
=== RUN   TestReauditC2FullHealthSummonPercentIs100
    REAUDIT C-2 满血灵兽 su.HP=42106 iHpPercent=100 (ok=true)
--- PASS: TestReauditC2FullHealthSummonPercentIs100 (0.00s)
=== RUN   TestReauditC3OpenFrameWireUsesModdedMax
    REAUDIT C-3 开战帧捕获长度=827 字节
--- PASS: TestReauditC3OpenFrameWireUsesModdedMax (0.00s)
=== RUN   TestReauditC4PlayerMPInfoUsesModdedMax
    REAUDIT C-4 MPInfo = mp=500 maxMP=700 (ok=true, 裸 MaxMP=500)
--- PASS: TestReauditC4PlayerMPInfoUsesModdedMax (0.00s)
=== RUN   TestReauditC5MPUpperClampAllKinds
    REAUDIT C-5 玩家 applyPlan 后 p.MP=700（上限 700）
    REAUDIT C-5 灵兽 applyPlan 后 su.MP=800（上限 800）
    REAUDIT C-5 敌人 applyPlan 后 e.MP=100（上限 100）
--- PASS: TestReauditC5MPUpperClampAllKinds (0.00s)
=== RUN   TestReauditC8PanelBattleParity
    REAUDIT C-8 装备+心法加成 = iHpMax:1 iMpMax:1
    REAUDIT C-8 面板上限 hp=12001 mp=801 / 战斗内上限 hp=12001 mp=801
--- PASS: TestReauditC8PanelBattleParity (0.01s)
=== RUN   TestReauditN1ResidualInt32PercentOverflow
    REAUDIT N-1 int32 路径=-43（随后被 if pct<0 钳成 0）；int64 路径=100
--- PASS: TestReauditN1ResidualInt32PercentOverflow (0.00s)
=== RUN   TestReauditB1RebindDeliversToNewSession
    REAUDIT B-1 旧会话收到 0 字节，新会话收到 8 字节
--- PASS: TestReauditB1RebindDeliversToNewSession (0.00s)
=== RUN   TestReauditM2BroadcastActiveExcludesClosedSession
    REAUDIT M-2 活跃会话收到="18,1"，掉线会话收到=""
--- PASS: TestReauditM2BroadcastActiveExcludesClosedSession (0.00s)
=== RUN   TestReauditC7ManaBurnEmitsMpPercent
    REAUDIT C-7 捕获 iMpPercent 行: 15,100001,iMpPercent,0
    REAUDIT C-7 捕获帧数=1，iMpPercent 行=1，iHpPercent 行=2
--- PASS: TestReauditC7ManaBurnEmitsMpPercent (0.39s)
=== RUN   TestReauditC6LingerMPUsesEffectiveDelta
    REAUDIT C-6 mp 行值=900 (found=true)，iMpPercent=100 (found=true)
--- PASS: TestReauditC6LingerMPUsesEffectiveDelta (0.08s)
=== RUN   TestReauditC6LingerMPZeroMaxNoPanic
    REAUDIT C-6 maxMP==0 场景未 panic，plan=false
--- PASS: TestReauditC6LingerMPZeroMaxNoPanic (0.04s)
PASS
ok  	fs2server	7.171s
```

> 全部 12 例 PASS，退出码 0。C-3 的断言是**字节级**的：抓到的开战帧中确实包含 `15,301,iHpPercent,23` 与 `15,301,iHpMax,42106`，且**不含** `15,301,iHpPercent,100`——即原报告「开战 100% → 受伤后 21%」的跳变已消失。

### 2.4 复核时的代码状态与外部干扰声明

**必须声明**：`E:\封神2\fs2_server` 目录下**存在并发的开发会话**，在本次复审全程持续改动同一包（新增未跟踪文件 `home_config.go` / `home_state.go` / `home_effects.go` / `home_*_internal_test.go` 等）。其表现与影响：

- 复审期间曾出现包编译失败：`home_state.go:785: assignment mismatch: 2 variables but HomeHarvestItem returns 3 values`（并发会话改了 `home_config.go:166` 的签名，调用方尚未跟上）。**该失败与本次复审无关**——本次复审未修改任何产品代码。
- 该失败在本方重试时已自行消失（`go build .` → `BUILD_EXIT=0`）。
- 全量 `go test .` 的失败项**全部落在并发会话的家园系统测试**（见 §2.5），与战斗 / RPC / 血蓝链路无关。

本次复审自身只做两件事：**新增 1 个临时测试文件**与**新增 1 个文档**，不触碰任何已跟踪产品代码。

### 2.5 运行的命令与结果

```
# 1) 构建
cd E:\封神2\fs2_server; $env:GOFLAGS='-mod=mod'; go build .
BUILD_EXIT=0

# 2) 静态检查
cd E:\封神2\fs2_server; $env:GOFLAGS='-mod=mod'; go vet .
VET_EXIT=0

# 3) 本次复审自建测试（12 例，全部 PASS）
cd E:\封神2\fs2_server; $env:GOFLAGS='-mod=mod'; go test . -run 'TestReaudit' -v
ok  	fs2server	7.171s     EXIT=0

# 4) 全量测试（并发会话家园系统未完成 → 失败项与其无关）
cd E:\封神2\fs2_server; $env:GOFLAGS='-mod=mod'; go test .
--- FAIL: TestHomeConfigParsed            （加载家园配置失败: 灵材 L032 的收获物品 ZH00301 不存在于 info_client_item）
--- FAIL: TestHomeEffectsTableLoaded      （同上）
--- FAIL: TestHomeEffectStacking          （建造提速取最高=0 want 50）
--- FAIL: TestHomeEffectsScaleDurations   （放置 B011 失败: 家园系统未就绪）
--- FAIL: TestHomeBreedSpeedEffect        （放置 B001 失败: 家园系统未就绪）
--- FAIL: TestHomeLingqiPerDayOnCrossDay  （跨天灵气=100 want 250）
--- FAIL: TestHomeServantCapEffect        （panic: nil pointer dereference @ home_effects_internal_test.go:116）
FAIL	fs2server	147.842s

# 4b) 排除并发会话的家园测试后重跑（战斗侧干净信号，Go 1.27.0）
cd E:\封神2\fs2_server; $env:GOFLAGS='-mod=mod'; go test . -skip 'TestHome'
ok  	fs2server	255.359s     SKIPTEST_EXIT=0
```

**结论**：战斗 / RPC / 血蓝链路**没有一条测试失败**。全量失败 100% 来自并发会话尚未完工的「家园」系统（`home_*` 系列，均为未跟踪新文件）。
---

## 3. 逐条复核

每条给出：**判定** / **修复位置（当前行号）** / **复核方式** / **实测或代码证据** / **结论**。

### 3.1 阻断级

#### B-1 ✅ 已修复 — 重登后 `fs.Sessions` 不重绑

- **修复位置**
  - `login.go:706-713` — 顶号时把共享 `BattleState` 的会话登记迁到新连接，并回填 `sess.battle`：
```
old := s.lookupSession(st.UID)
s.registerSession(st.UID, sess)
// 战斗内顶号：把共享 BattleState 的会话登记迁到新连接，并回填 sess.battle。
if old != nil && old != sess && old.battle != nil {
    if old.battle.rebindSession(st.UID, sess) {
        sess.battle = old.battle
    }
}
```
  - `fightparty.go:292-306` — `rebindSession`：战斗已收场（`!Active || fs.Finishing`）时不迁移，收场帧走 `byUID` 兜底。
  - `fightparty.go:372-389` — `sendBattleTo` 改为「战斗登记表优先，且命中的会话必须 `!sess.closed.Load()`；否则回落 `s.lookupSession(uid)`」。
  - `login.go:1376` — `sess.closed.Store(true)`，让已关闭连接能被正确识别并跳过。
- **复核方式**：L1 代码 + L2 实测（`TestReauditB1RebindDeliversToNewSession`）
- **实测**：旧会话（`closed=true`）收到 **0 字节**；重绑后的新会话收到 **8 字节**（`66,1` 帧）。同时断言旧会话**没有**收到任何帧。
- **结论**：**真闭环**。原描述的「重登玩家收不到任何战斗帧」不再成立；且已关闭连接不会继续吃掉帧。

#### B-2 ✅ 已修复 — 旧连接 logout 无 `owned` 守卫就 `killTurnTimer`

- **修复位置**
  - `login.go:1386` — `owned := a.State != nil && s.lookupSession(a.State.UID) == sess`（属主判定）。
  - `login.go:1391-1393` — 退战只对属主生效：`if owned && sess.battle != nil { s.exitPlayerFromFight(...) }`。
  - `login.go:1428-1430` — `if owned { s.unregisterSession(a.State.UID, sess) }`。
  - `login.go:1435-1437` — 回合超时只在**战斗已收场**时才杀：
```
if fs := sess.battle; fs != nil && owned && (fs.Finishing || !fs.Active) {
    fs.killTurnTimer()
}
```
- **复核方式**：L1 代码 + L2 旁证（`TestReauditB1RebindDeliversToNewSession` 走同一条 `closed` 路径）
- **结论**：**真闭环**。旧连接迟到 logout 不再触碰共享战斗的回合超时，僵死链条被切断。

### 3.2 严重级

#### C-1 ✅ 已修复 — 灵兽血量钳制用裸 `s.MaxHP`

- **修复位置**
  - `fightturn.go:2954-2963` — 新增 `clampUnit(cur, delta, max)` 统一上下限钳制。
  - `fightturn.go:2970-3013` — `applyPlan` 的 6 个 hp/mp 分支（玩家 / 灵兽 / 敌人 × hp / mp）全部改为 `clampUnit(cur, delta, fs.unitMaxHP / unitMaxMP(fid))`。
- **复核方式**：L2 实测（`TestReauditC1SummonClampUsesModdedMax`）
- **实测**：`HPInfo = hp=10000 maxHP=42106`（裸 `MaxHP=10000`）；`applyPlan` 回满后 **`su.HP=42106`**。修复前该值为 10000（被裸上限钉住）。
- **结论**：权威血量与上报上限**同一口径**，不再存在 3 倍差。

#### C-2 ✅ 已修复 — 满血灵兽 `iHpPercent` 永远到不了 100

- **修复位置**：随 C-1 消解。`fighteffect.go:4799-4812` 的 `hpPercentAfter` 未改，但它的分母来自 `HPInfo`，而 `HPInfo` 的上限已统一到 `unitMaxHP`。
- **复核方式**：L2 实测（`TestReauditC2FullHealthSummonPercentIs100`）
- **实测**：满血灵兽 `su.HP=42106` → `iHpPercent=100`（修复前为 23）。
- **结论**：**闭环**。

#### C-3 ✅ 已修复 — 开战 15 帧裸上限 vs 受伤后叠加上限（血条跳变）

- **修复位置**
  - `fightflow.go:1619-1653` — 开战 15 帧的 `addProps` 闭包改为直接取 `fs.HPInfo(id)` / `fs.MPInfo(id)`，百分比统一 0..100 钳制，不再自建公式。
  - `fighttrigger.go:955-975` — 灵兽换宠 / 召唤的 15 帧同样改走 `HPInfo/MPInfo`（注释明写「上限走 HPInfo/MPInfo（单一真值源），与伤害帧同口径」）。
- **复核方式**：**L2 端到端抓帧**（`TestReauditC3OpenFrameWireUsesModdedMax`）——用假 `net.Conn` 捕获 `sendBattleOpenFrames` 的真实下行字节，经 `proto.DecodeChunkErr` 解码后断言：
  - 含 `15,301,iHpPercent,23`（10000 / 42106 = 23%，叠加上限口径）
  - **不含** `15,301,iHpPercent,100`（裸上限口径——修复前就是这个值）
  - 含 `15,301,iHpMax,42106`（上报上限已含 stat_mod）
  - 含 `15,1,iHpPercent,100`（玩家满血 100%，未被误伤）
- **结论**：**闭环**。原「血条从 100% 跳到 21%」的跳变在字节级已不可复现。

#### C-4 ✅ 已修复 — `MPInfo` 玩家分支不套 `mpMaxWithMods`

- **修复位置**：`fightflow.go:902-918` — `unitMaxMP` 玩家分支：`base := clampInt32(int64(p.MaxMP) + int64(p.GearMPMax))` → `fs.mpMaxWithMods(fid, base)`；`MPInfo` 改为调用 `unitMaxMP`。
- **复核方式**：L2 实测（`TestReauditC4PlayerMPInfoUsesModdedMax`）
- **实测**：状态层 `iMpMax=200` 时，`MPInfo = mp=500 maxMP=700`（修复前为 500）。
- **结论**：**闭环**。`HPInfo` / `MPInfo` 现已完全同构。

#### C-5 ✅ 已修复 — `applyPlan` 的 `"mp"` 分支无上限钳制

- **修复位置**：`fightturn.go:2970-3013` — 玩家 / 灵兽 / 敌人 三个 `"mp"` 分支均改为 `clampUnit`，上限分别取 `fs.unitMaxMP(fid)` 与敌人 `e.MaxMP`。
- **复核方式**：L2 实测（`TestReauditC5MPUpperClampAllKinds`）
- **实测**：一次施加上限回蓝（`Value=100000`）后
  - 玩家 `p.MP=700`（上限 700 = 500 + iMpMax 200）
  - 灵兽 `su.MP=800`（上限 800 = 500 + iMpMax 300）
  - 敌人 `e.MP=100`（上限 100）
- **结论**：**闭环**。三类单位全部不越界，`iMpPercent` 不再可能 > 100。

#### C-6 ✅ 已修复 — Linger 回蓝：行值与百分比口径分裂 + `maxMP` 缺 `>0` 守卫

- **修复位置**：`fightturn.go:1634-1646` — 两个子缺陷同时修复：
```
if mp, maxMP, ok := fs.Ctx.MPInfoOf(lt.Target); ok && maxMP > 0 {   // ← 补 >0 守卫
    v, err := evalSkillExpr(lt.Formula, lt.Scope)
    if err == nil && v > 0 {
        remain := int64(mp) + int64(v)
        if remain > int64(maxMP) { remain = int64(maxMP) }
        if eff := remain - int64(mp); eff > 0 {          // ← 改用有效增量
            it.val = int32(eff)
            it.pct = int32(remain * 100 / int64(maxMP))
            it.hasVal = true
            it.mp = true
        }
    }
}
```
  （同构的第二处 `it.mpVal` 位于 `fightturn.go:1714` 一带）
- **复核方式**：L2 实测（2 例）
  - `TestReauditC6LingerMPUsesEffectiveDelta`：构造 `LingerTick{RestoreMP:true, Formula:"2000"}`，当前法力 100 / 上限 1000 → 可加仅 900。实测 **mp 行值 = 900**（修复前写入的是未钳位的 2000），`iMpPercent = 100`。**行值与百分比现已同源**。
  - `TestReauditC6LingerMPZeroMaxNoPanic`：`MaxMP=0` 的脏档场景**未 panic**（旧代码 `remain*100/int64(maxMP)` 会整数除零）。
- **结论**：**闭环**。两个子缺陷（口径分裂 / 除零 panic）都已消除。

#### C-7 ✅ 已修复 — 玄关「法力燃烧」等 MP 行不生成 `15 iMpPercent`

- **修复位置**：`xuanguan_mechanics.go:1359-1414`（`mechCastRows`）— 统计循环由「只收 `Kind=="hp"`」改为 hp / mp 双收，并按 `fs.Ctx.MPInfoOf(t)` 产出 `iMpPercent`：
```
for t, d := range mps {
    mp, maxMP, ok := fs.Ctx.MPInfoOf(t)
    if !ok || maxMP <= 0 { continue }
    pct := int32((int64(mp) + int64(d)) * 100 / int64(maxMP))
    if pct < 0 { pct = 0 }
    if pct > 100 { pct = 100 }
    g.Percents = append(g.Percents, PercentRow{Target: t, Prop: "iMpPercent", Value: pct})
}
```
- **复核方式**：L2 实测（`TestReauditC7ManaBurnEmitsMpPercent`）— 复用仓库既有 `captureSession` 夹具跑玄关「法力燃烧」一回合，捕获真实下行帧。
- **实测**：抓到 **`15,100001,iMpPercent,0`**（法力被烧到 0，蓝条归零）。修复前该帧**完全没有** `iMpPercent` 行（头顶蓝条静止）。
- **结论**：**闭环**。

#### C-8 ✅ 已修复（口径 A） — 装备/心法的 `iHpMax/iMpMax` 只进面板不进战斗

- **修复位置**
  - `fightflow.go:837-861` — 新增 `GearHPMaxBonus(st)` / `GearMPMaxBonus(st)`，汇总**装备 + 心法**的 `iHpMax/iMpMax`。
  - `fightflow.go:879-920` — `unitMaxHP` / `unitMaxMP` 的玩家分支：`base := clampInt32(int64(p.MaxHP) + int64(p.GearHPMax))`，再叠状态层 / stat_mod。
  - `fightparty.go:33-38` — `FightPlayer` 新增独立字段 `GearHPMax / GearMPMax`，注释明写「`MaxHP/MaxMP` 永远是存档基础值，收场写回只用它俩——装备加成绝不能并进 `MaxHP`」。
  - `fightflow.go:1443` — 开战初始化：`GearHPMax: GearHPMaxBonus(pst), GearMPMax: GearMPMaxBonus(pst)`。
- **复核方式**：L2 实测（`TestReauditC8PanelBattleParity`）
- **实测**：心法「紫薇」(10011) 夹具下
  - 装备 + 心法加成 = `iHpMax:1 iMpMax:1`（夹具有效性自检：加成必须 > 0，否则测试直接失败）
  - **面板上限 hp=12001 mp=801 / 战斗内上限 hp=12001 mp=801** — 完全一致
  - 存档基础值未被污染（`p.MaxHP` 仍为 12000）
- **结论**：**闭环**，且采用的是原报告推荐的**口径 A**（战斗上限与面板一致），同时规避了「收场把临时加成写进存档」的副作用。

#### C-9 ✅ 已修复 — `FinishFight` 取 `sess.battle` 而非传入的 `fs`

- **修复位置**：`fightflow.go:1876-1889` — 函数签名改为 `FinishFight(fs *BattleState, sess *session, win bool)`，首行即 `fs.stopBattleTimer()`，并执行 `unregisterBattle`；后续所有操作基于传入的 `fs`，不再依赖 `sess.battle`。
- **复核方式**：L1 代码（唯一调用点全查）+ L2 旁证（`TestReauditB1RebindDeliversToNewSession` 中会话 `battle` 与 `fs` 已解耦仍能正确投递）
- **结论**：**闭环**。收场不再可能因 `sess.battle` 为空而漏收场。

#### C-10 ✅ 已修复 — `StartPartyFight` 无「已在战斗中」守卫

- **修复位置**
  - `fightflow.go:1387-1401` — 双重守卫：`leaderSess.battle.Active` 与 `s.IsInBattle(uid)`。
  - `server.go:420-430` — `IsInBattle` 以 `battleReg` 登记表为主判据（不再依赖 session 存活）。
  - `server.go:433-455` — `registerBattle / unregisterBattle`，注销时校验 `fs` 一致性。
- **复核方式**：L1 代码 + 全量测试日志旁证——实测日志出现 `fight: uid=100002 已在战斗中，拒绝重复入场`（重复入场被拦下）。
- **结论**：**闭环**。

### 3.3 一般级

#### M-1 ✅ 已修复 — 重登后 325/324 静默丢弃但活跃分母仍算它

- **修复位置**
  - `login.go:713` — 顶号后回填 `sess.battle = old.battle`，325/324 的入口守卫（`sess.battle == nil`）不再误杀。
  - `fightparty.go:245-265` — `activeParticipantUIDs` 增加「连接是否已断」判据：
```
if fs.hasSessionTable() {
    if sess := fs.sessionOf(uid); sess == nil || sess.closed.Load() {
        continue // 已掉线/已摘除会话
    }
}
```
- **复核方式**：L1 代码 + L2 旁证（`TestReauditM2BroadcastActiveExcludesClosedSession` 验证 `closed` 会话被剔除出活跃集合）
- **结论**：**闭环**。原报告指出「B-1 修复后本条自动消解」，已按预期消解，并额外补上了 `closed` 判据。

#### M-2 ✅ 已修复 — `beginNextTurn` 内 66/6 与 18/19/16 口径不一致

- **修复位置**
  - `fightturn.go:1225-1227` — 回合段三帧改为 `s.broadcastBattleActive(fs, ...)`，与同段 66 / 6 的 `fs.activeParticipantUIDs()` 同口径。
  - `fightparty.go:405-412` — 新增 `broadcastBattleActive`，基于 `activeParticipantUIDs()` 逐人下发。
- **复核方式**：L2 实测（`TestReauditM2BroadcastActiveExcludesClosedSession`）
- **实测**：两个玩家中一个会话 `closed=true` 时，`broadcastBattleActive` 的结果为 **活跃会话收到 `"18,1"`、掉线会话收到空**。
- **结论**：**闭环**。

#### M-3 ✅ 已修复 — `unregisterSession` TOCTOU

- **修复位置**：`server.go:472-479` — 在 `byUIDMu` **同一把锁内**先比较 `s.byUID[uid] != sess`，只有仍是本连接才 delete。
- **复核方式**：L1 代码（逐行）
- **结论**：**闭环**。旧连接迟到的 logout 不再误删新连接的登记。

#### M-4 ✅ 已修复 — 收场帧优先取陈旧的 `fs.Sessions[uid]`

- **修复位置**：`fightflow.go:1977-1979` — 收场帧解析顺序改为 `lookupSession(uid)` 优先、`fs.sessionOf(uid)` 兜底。
- **复核方式**：L1 代码
- **结论**：**闭环**。收场帧投递给当前真实连接。

#### M-5 ✅ 已修复 — 无整场战斗超时兜底

- **修复位置**
  - `fightturn.go:284` — `const fightMaxDurationDefault = 10 * time.Minute`。
  - `fightturn.go:287-311` — `armBattleTimer` / `stopBattleTimer`。
  - `fightflow.go:1526-1531` — 开战时按 `s.FightMaxDuration`（`server.go:112`，<= 0 用默认 10 分钟）装载整场兜底计时器，到期强制收场。
  - `fightflow.go:1881` — 收场时 `fs.stopBattleTimer()`。
- **复核方式**：L1 代码 + **全量测试日志旁证**：实测日志出现 `fight: 整场超时强制收场 uid=100002 turn=1`（兜底路径真实触发）。
- **结论**：**闭环**。

#### M-6 ✅ 已修复 — 开战 15 帧 MP 推裸值；`fp.MP` 不随 mods 重算

- **修复位置**
  - `fightflow.go:1496-1502` — 开战满血改为按**最终上限**同时初始化血与蓝：
```
if mx, ok := fs.unitMaxHP(fp.HeroFID); ok && mx > 0 { fp.HP = mx }
if mx, ok := fs.unitMaxMP(fp.HeroFID); ok && mx > 0 { fp.MP = mx }
```
  - `fightflow.go:1619-1653` — `addProps` 改走 `HPInfo/MPInfo`（原三处分母口径全部统一）。
- **复核方式**：L1 代码 + L2 旁证（`TestReauditC3OpenFrameWireUsesModdedMax` 抓到玩家帧 `15,1,iHpPercent,100`，即蓝 / 血分母同源后满血仍为 100%）
- **结论**：**闭环**。原报告的三处子问题（初始化、上限、15 帧）均已处理。

### 3.4 提示级

#### N-1 ⚠️ 部分修复 — 百分比运算使用 int32

- **已修复部分**：审计原文点名的两处已改为 int64 中间量：
  - `fightturn.go:3304` — `Value: int32(int64(hp) * 100 / int64(maxHP))`
  - `xuanguan_mechanics.go:1392` / `:1406` — `int32((int64(hp) + int64(d)) * 100 / int64(maxHP))`
- **未修复部分（本次复审新发现，编号 R-1）**：另有 **4 处同型 int32 乘法**未被覆盖 ——
```
fightflow.go:1627    pct = hp * 100 / hpMax        // 开战 15 帧 addProps（玩家/敌人/灵兽共用）
fightflow.go:1637    mpPct = mp * 100 / mpMax      // 开战 15 帧 addProps
fighttrigger.go:962  pct = hp * 100 / hpMax        // 灵兽换宠/召唤 15 帧
fighttrigger.go:972  mpPct = mp * 100 / mpMax      // 灵兽换宠/召唤 15 帧
```
  这 4 处与其后紧跟的 `if pct < 0 { pct = 0 }` 钳制组合，会在 `hp > 21,474,836` 时把溢出后的负数**钳成 0**（血条直接空）。
- **复核方式**：L1 代码 + L2 实测（`TestReauditN1ResidualInt32PercentOverflow`）
- **实测**：`hp=30000000, hpMax=30000000` 时，int32 路径算出 **-43**（随后被钳成 0），int64 路径为 **100**。
- **结论（复审时点）**：**部分修复**。原报告点名的两处已修好，但同类写法仍有 4 处残留。当前数值量级（上限 ≤ 42106）**不可达**，属将来隐患，与原报告的可达性判断一致。
- **→ 第二轮（2026-12-09）已全部修复**：这 4 处 + 全部 23 处百分比计算收敛到 `battlePct` 单一真值源，详见 §7.1 / §7.2。

#### N-2 ✅ 已修复 — 玄关「同生共死」复活的百分比口径

- **修复位置**：`xuanguan_mechanics.go:1464-1470` — 复活时先把权威血量置满（`e.HP = e.MaxHP`），再按**权威血量**算百分比：
```
e.HP = e.MaxHP
pct := int32(100)
if e.MaxHP > 0 {
    // 权威血量已置满（上一行 e.HP = e.MaxHP），百分比必须按它算；
    // 旧代码用 twinPending 的 gain，revive_percent≠100 时会与 iHp 打架。
    pct = int32(int64(e.HP) * 100 / int64(e.MaxHP))
}
```
- **复核方式**：L1 代码（逐行）
- **结论**：**闭环**。复活帧的 `iHp` 与 `iHpPercent` 现已同源；且原报告指出的「`revive_percent≠100` 时与 `iHp` 打架」场景已消除。

#### N-3 ✅ 已修复 — int32 转换无钳位 / 导入无范围校验

- **修复位置**
  - `fightflow.go:1441-1442` — 开战初始化：`MaxHP: clampInt32(int64(pst.HPMax))` / `MaxMP: clampInt32(int64(pst.MPMax))`；`clampInt32` 定义于 `fightflow.go:866`。
  - `migrate.go:274` — 新增 `clampUint32(n int64) uint32`，导入侧对超范围值夹取。
- **复核方式**：L1 代码
- **结论**：**闭环**。

#### N-4 ❌ 未修复（修复方明示不裁剪） — `iHp/iMp/iHpMax/iMpMax` 客户端无监听（死通道）

- **现状**：这 4 个 prop 仍照发 —— `fightturn.go:882-886`、`summon_switch.go:217-221`、`xuanguan_mechanics.go:1488-1492`（另有 `:1612-1613`）。
- **复核方式**：L1 代码（全仓 `Prop: "iHpMax" / "iHp" / "iMpMax" / "iMp"` 检索）
- **判定**：**未修复，但可接受**。原报告已定性为「**无害**（不产生错误），但每单位每次发包多占 4 行帧体」；修复方的实施说明中即把「裁剪死 prop」列为 P3 可选项并明确未做。**不影响任何一条已闭环 finding 的正确性**。
- **建议（复审时点）**：若要裁剪，只能删帧里的那几行，**不能删服务端百分比计算所依赖的源数据**（`HPInfo/MPInfo` 仍需 `iHpMax/iMpMax`）。
- **→ 第二轮（2026-12-09）结论更正：不能裁剪。** 原结论只核对了头顶血条的监听点（`fighter.lua.dec` 只监听 `iHpPercent/iMpPercent`），漏看了**战斗内属性面板与技能面板**——它们真实消费这 4 个 prop。裁掉会让战斗中属性面板的血蓝量程归零、气血/法力文字变 0。证据与详见 §7.3。

#### N-5 ❌ 未修复（可接受） — `remain*100/maxHP` 向零截断

- **现状**：`fighteffect.go:4811` 仍为 `return int32(remain * 100 / int64(maxHP)), true`。
- **复核方式**：L1 代码
- **判定（复审时点）**：**未修复，但可接受**。原报告自身已判定为「显示取整，最大偏差 1 个百分点，不构成逻辑不一致」，并注明「真实偏差源是 C-1/C-2，不是这里的取整」——C-1/C-2 现已闭环，剩余偏差确属纯取整。若要严格对齐，可改 `(remain*100 + maxHP/2) / maxHP`。
- **→ 第二轮（2026-12-09）已修复**：新增 `battlePct` 统一口径（四舍五入 + 钳 0..100），全仓 23 处计算点同步收敛，详见 §7.2。
---

## 4. 残留与新增问题

### 4.1 R-1（提示级）— N-1 同类残留：4 处 int32 百分比乘法

**位置**
```
fightflow.go:1627      pct = hp * 100 / hpMax
fightflow.go:1637      mpPct = mp * 100 / mpMax
fighttrigger.go:962    pct = hp * 100 / hpMax
fighttrigger.go:972    mpPct = mp * 100 / mpMax
```
**成因**：审计原报告在 N-1 中只点了 `fightturn.go` 与 `xuanguan_mechanics.go` 两处；修复方按单点修复，未做同类扫描。
**触发条件**：`hp > 21,474,836`（int32 上限 / 100）时乘法溢出为负，随后被紧随的 `if pct < 0 { pct = 0 }` 钳成 **0** —— 满血单位的头顶血条直接显示 0%。
**当前可达性**：不可达。当前血量上限量级 ≤ 42106（灵兽 stat_mod 场景），离阈值还差 3 个数量级。
**建议**（4 处同型，一行改法）：
```
pct = int32(int64(hp) * 100 / int64(hpMax))
mpPct = int32(int64(mp) * 100 / int64(mpMax))
```
与已修复的 `fightturn.go:3304` 写法完全一致。

> **→ 第二轮（2026-12-09）已修复**：不再逐点手改 int64，而是引入 `battlePct` 单一真值源（int64 中间量 + 四舍五入 + 钳 0..100），全仓 23 处计算点统一走它——逐点改 int64 只能解决溢出，解决不了「同一血量在不同帧算出不同百分比」。详见 §7.1 / §7.2。

### 4.2 R-2 / N-4（提示级）— 死 prop 仍每帧下发

**位置**：`fightturn.go:882-886`、`summon_switch.go:217-221`、`xuanguan_mechanics.go:1488-1492` / `:1612-1613`。
**性质**：`iHp` / `iMp` / `iHpMax` / `iMpMax` 客户端不消费（客户端只监听 `iHpPercent` / `iMpPercent`）。**不影响任何计算结果**，只是每单位每次发包多占 4 行帧体。
**判定（复审时点）**：可接受，属刻意保留（便于排查与日志比对）。若日后要裁剪，**只删帧里的这几行**，绝不能删 `HPInfo/MPInfo` 所依赖的源数据。

> **→ 第二轮（2026-12-09）结论更正：这 4 个 prop 不是死通道，**不得裁剪**。客户端战斗内属性面板（`fight/ui/fight_prop_wnd.lua.dec`）用 `iHpMax/iMpMax` 设血蓝条**量程**（`set_range`）、用 `iHp/iMp` 设**当前值游标**（`pos_to`）并显示「气血: 当前/上限」气泡；战斗技能面板（`fight/ui/fight_skill_wnd.lua.dec:128`）读 `iMp`。详见 §7.3。

### 4.3 N-5（提示级）— 向零截断未处理

**位置**：`fighteffect.go:4811`。**判定**：可接受（见 §3.4 N-5）。

### 4.4 其他观察（不构成 finding，仅供后续参考）

1. **单一真值源已建立，建议纳入维护约定。** `unitMaxHP / unitMaxMP` 是本次修复的核心成果——它把「某单位血 / 蓝上限」从 4 套口径收敛为 1 套。后续任何新增的血蓝计算点，**都应只调这两个函数**，不要再写第二套公式（如本次残留的 4 处 int32 百分比，正是新写的公式绕开了真值源）。
2. **口径 A 的边界。** 本次把装备 / 心法的 `iHpMax/iMpMax` 并入战斗上限，但**没有**把面板侧的其他加成键（攻击、防御、速度、五行等）并入战斗属性——那属于属性加成专项 A-1 / A-2 的范围，本次未复核（见 §5）。因此「面板 vs 战斗」目前只在**血蓝上限**这一维度上对齐，其余维度仍不一致。
3. **收场写回安全。** `GearHPMax / GearMPMax` 是独立字段，收场写回只取 `MaxHP / MaxMP`（存档基础值），实测已断言存档未被污染。这条不变量建议保留为长期回归项。
4. **并发会话的构建不稳定是长期风险。** 复审期间该目录同时存在多条开发流（家园、护送、万兽等），包会间歇性编译失败。建议后续审核要求「先冻结并发写入」或「按 commit 固定代码基线」再取证，否则复审结论可能被后续改动推翻。
---

## 5. 范围外说明

### 5.1 属性加成专项（A-1…A-14）不在本次复审范围

属性加成「面板 vs 战斗」一致性专项共 14 条，见 `docs/attr_bonus_panel_vs_battle_audit.md`。本次复审的用户请求只点名了第 1 份报告（战斗 RPC 推送 + 头顶血蓝）的 23 条，因此 **A-1…A-14 未逐条复核**。

但需明确标注以下交叉影响（均为**未经本次实测**的静态观察）：

| 属性专项条目 | 与本次修复的关系 | 本次复审结论 |
|---|---|---|
| C-8（口径 A） | 装备 / 心法的 `iHpMax/iMpMax` 并入战斗上限 | ✅ **本次已修复并实测**（§3.2 C-8） |
| A-1 / A-2 | 战斗侧未全量合并装备 / 心法加成（攻击、防御、速度、五行等 13 个键） | ⚠️ **仍开放**，本次未复核 |
| A-3…A-14 | 面板刷新覆盖、灵兽 / 敌方口径、死键与无消费方等 | ⚠️ **仍开放**，本次未复核 |

**结论**：本次修复**没有**解决属性加成专项的核心问题——「面板显示但战斗不生效」的 13 个属性键仍然存在，只是**血蓝上限**这一类被单独修好了。

### 5.2 客户端侧

本次仅把客户端反编译文件（`_offline/exported/game/fight/*.lua.dec`）用作 N-4「客户端不消费哪些 prop」的字段语义佐证，未做客户端全面审计。

---

## 6. 交付物与清理确认

### 6.1 本次复审交付物

| 文件 | 说明 |
|---|---|
| `docs/combat_rpc_hpmp_fix_reaudit.md` | 本报告（修复复审，23 条逐条复核） |
| `docs/combat_rpc_hpmp_audit.md` | 阶段 1 原始审核报告，**内容未改**，仅在顶部加了一行指向本复审的指针 |

### 6.2 临时文件清理确认

- 本次复审自建的临时验证测试 `zz_tmp_reaudit_internal_test.go`（12 例）**已在交付前删除**。
- 清理后实测：`Test-Path zz_tmp_reaudit_internal_test.go` = `False`；`git status --porcelain` 中已无该文件。
- **本次复审对工作区的全部改动 = 3 项**：① 新增 `docs/combat_rpc_hpmp_fix_reaudit.md`；② 在未跟踪文件 `docs/combat_rpc_hpmp_audit.md` 顶部**追加 1 行**指针（其余内容未改）；③ 新增并**已删除**临时测试 `zz_tmp_reaudit_internal_test.go`。
- 第一轮结束时工作区 `git status --porcelain` 共 500 条；**第二轮结束时实测 501 条**。绝大多数条目来自**修复方的修复产物**与**并发开发会话的新文件**（`home_*`、`escort`、`wanshou_quest`、`cmd/resethome` 等），**不是本次复审引入**；本方第二轮的增量已逐项列在 §6.3。
- **未修改任何已跟踪产品代码**；未修改修复方的任何文件。
- **第二轮（2026-12-09）起，本文件不再是「只读」**：经用户授权，已按 §7 修改产品代码（`battlePct` 单一真值源、面板/战斗属性同源验证），并同步更新了 5 处断言旧取整口径的既有测试。曾一度实施的「灵兽入场满血」改动经复核判定为误判，**已全部回退**（§7.4）。

### 6.3 第二轮（2026-12-09）对工作区的改动清单

**产品代码（7 个文件，全部围绕「百分比单一真值源」这一件事）**

| 文件 | 改动 |
|---|---|
| `fightflow.go` | 新增单一真值源 `battlePct`（定义 `:883`）；`:1647` / `:1657` 改走它 |
| `fighttrigger.go` | `:962` / `:972` 改走 `battlePct` |
| `fighteffect.go` | `:1535` / `:2339` / `:4811` 改走 `battlePct` |
| `fightturn.go` | `:1644` / `:1661` / `:1690` / `:1715` / `:1755` / `:1895` / `:2138` / `:2661` / `:2881` / `:3305` 改走 `battlePct` |
| `xuanguan_mechanics.go` | `:1396` / `:1414` / `:1477` 改走 `battlePct` |
| `summon_switch.go` | `:186` / `:196` 改走 `battlePct`；另有 R-3 回退后保留的口径注释 `:409-412` |
| `fighthandler.go` | `:793` 改走 `battlePct` |

**测试**

| 文件 | 改动 |
|---|---|
| `fight_pct_caliber_internal_test.go` | **新增（永久）**，5 例：取整口径表 / int32 溢出 / 帧间百分比一致 / 面板 vs 战斗加成键 / 灵兽入场同源 |
| `fighthandler_internal_test.go:458` | 断言改走 `battlePct` |
| `fighteffect_internal_test.go:54` | 断言改走 `battlePct`（91 → 92） |
| `fightturn_internal_test.go:699` | 断言改走 `battlePct`（97 → 98） |
| `fightturn_internal_test.go:964` | 断言改走 `battlePct`（97 / 95 → 98 / 96） |
| `xk_161_163_test.go:438` | 期望值改走 `battlePct` |

**文档**

| 文件 | 改动 |
|---|---|
| `docs/combat_rpc_hpmp_fix_reaudit.md` | 本文件：新增 §7 全节、§6.3；更正 §1.1 / §1.2 / §1.3 / §4.1 / §4.2 / §6.2 / §7.1 |
| `docs/combat_rpc_hpmp_audit.md` | 顶部追加 2 行指针（阶段 1 正文未改） |
| `docs/attr_bonus_panel_vs_battle_audit.md` | 顶部追加 1 行指针（A-1 / A-2 状态） |

**已回退**：R-3 的两处改动（`summon_switch.go` 入场回满、`fightturn.go` 退出归一）**已全部还原**，工作区不含其残留。

---

## 7. 残留修复记录（2026-12-09 第二轮）

> 本节记录复审结论之后的**第二轮修复**。涉及产品代码改动，已获用户授权（范围：R-1 + N-5 + N-4 + 属性加成 13 键）。

### 7.1 R-1 / N-1：int32 溢出 → 统一真值源 `battlePct`

**做法**：不逐点把 int32 改成 int64（那只能解决溢出，解决不了「同一血量在不同帧算出不同百分比」），而是新增唯一口径函数：
```
// fightflow.go（clampInt32 之后）
func battlePct(cur, max int32) int32 {
	if max <= 0 {
		return 0
	}
	if cur < 0 {
		cur = 0
	}
	if cur > max {
		cur = max
	}
	return int32((int64(cur)*100 + int64(max)/2) / int64(max))
}
```
**覆盖的 23 处计算点**（全部 `iHpPercent` / `iMpPercent` 出口，行号为**改后**当前行号；函数定义在 `fightflow.go:883`）：

| 文件 | 行（改后） | 说明 |
|---|---|---|
| `fightflow.go` | 1647 / 1657 | 开战 15 帧 `addProps`（**R-1 的 2 处 int32**） |
| `fighttrigger.go` | 962 / 972 | 灵兽换宠 / 召唤 15 帧（**R-1 的另 2 处 int32**） |
| `fighteffect.go` | 1535 / 2339 / 4811 | `emitMP` / 施法自耗血 / `hpPercentAfter` |
| `fightturn.go` | 1644 / 1661 / 1690 / 1715 / 1755 / 1895 / 2138 / 2661 / 2881 / 3305 | Linger 回蓝与回血、Linger 到期返蓝、重劫、盾到期回血、跳伤、续战 |
| `xuanguan_mechanics.go` | 1396 / 1414 / 1477 | 玄关 hp/mp 投影、同生共死复活 |
| `summon_switch.go` | 186 / 196 | 换宠 15 帧 |
| `fighthandler.go` | 793 | 施法扣蓝后的 `iMpPercent` |

> **计数口径**：改后全仓 `battlePct(` 调用点 = **23**（`fightflow` 2 + `fighttrigger` 2 + `fighteffect` 3 + `fightturn` 10 + `xuanguan_mechanics` 3 + `summon_switch` 2 + `fighthandler` 1），另有 1 处函数定义；测试文件中的引用另计。

**核验**：全仓检索 `100 / int64(` / `* 100 / hpMax` / `* 100 / mpMax` / `100 / maxHP` / `100 / maxMP` → **0 命中**（helper 之外无第二套公式）。

### 7.2 N-5：取整口径统一为四舍五入

- 旧口径：`remain * 100 / maxHP`（向零截断，最大偏低 1 个百分点）。
- 新口径：`battlePct` —— `(cur*100 + max/2) / max`，并钳 0..100。
- **为什么必须全量同步**：截断与四舍五入混用会让**同一血量在开战帧与伤害帧算出不同百分比**，血条反而会跳。所以 23 处一次性收敛，不做局部替换。
- **顺带修掉**：`xuanguan_mechanics.go` 的 hp/mp 投影此前可算出 >100 的百分比（治疗量超出上限时），现在钳到 100。

### 7.3 N-4：结论更正 —— **不得裁剪**

原审核 N-4 判定 `iHp/iMp/iHpMax/iMpMax` 是「死通道」，依据是客户端只监听 `iHpPercent/iMpPercent`（`E:\封神2\_offline\exported\game\fight\scene\fighter.lua.dec:125-134`）。**该依据只覆盖头顶血条**。本轮核对发现战斗内另有两处真实消费方：
```
// E:\封神2\_offline\exported\game\fight\ui\fight_prop_wnd.lua.dec（战斗属性面板）
iHp    = { { dep = "iHpMax", f = "pos_to",       t = "pro_hero_hp" } }        -- 当前值游标
iHpMax = { { f = "set_range",        t = "pro_hero_hp" },                 -- 血条量程
         { f = "set_tip_text", t = "pro_hero_hp",
           arg = function (...) return TEXT("气血:") .. iHp .. "/" .. value end } }
iMp    = { { dep = "iMpMax", f = "pos_to",       t = "pro_hero_mp" } }
iMpMax = { { f = "set_range",        t = "pro_hero_mp" }, ... }
```
- `E:\封神2\_offline\exported\game\fight\ui\fight_prop_wnd.lua.dec:6/11/26/31/83/90` 与 `ui2/fight_prop_wnd.lua.dec:6/26/101/108` —— 战斗属性面板：`iHpMax/iMpMax` 设**量程**，`iHp/iMp` 设**当前值游标**，并显示「气血: 当前/上限」。
- `E:\封神2\_offline\exported\game\fight\ui\fight_skill_wnd.lua.dec:128` 与 `ui2/fight_skill_wnd.lua.dec:142` —— 战斗技能面板读 `iMp`。
- 传输侧：`action_check_prop.lua.dec` 的 15 行处理会写入 `prop_mgr`，上述面板正是从 `prop_mgr` 取值。

**结论**：裁掉这 4 个 prop 会让**战斗中打开的属性面板血蓝量程归零、气血/法力文字变成 0**。因此 **N-4 不修**，并更正原审核结论；相应地 §1.3 的 R-2 作废。

### 7.4 R-3：**复核后判定为误判，改动已全部撤回**

> 本条是复审第二轮**自己新提出**的严重级发现（初稿：「灵兽入场未按叠加上限满血 → 开局 24% 血条」）。实施修复并跑全量测试后，**由两个既有测试的失败反查出该判断本身是错的**，遂全部回退，改为固化仓库的既定口径。本节保留这段往返记录 —— 「自己提的严重级结论被自己推翻」本身就是复核过程的一部分。

**初稿论断**（已作废）：「原审核 C-2 判定『满血灵兽 `iHpPercent` 永远到不了 100』，并认为『C-1 修复后本条自动消解』—— **这个推理不成立**：C-1 只改了**钳制上限**，没有改**入场血量**。」

**复核结论：上面的论断错了。** 四条依据：

| # | 依据 | 证据 |
|---|---|---|
| 1 | 灵兽血蓝的**既定口径**就是「上限涨了但当前血量不动」 | `summon_payload.go:44` 注释原文：「hp/mp 当前值不叠加：上限涨了但当前血量不动（激活技能/内丹不回血）」 |
| 2 | 面板与战斗**同源**，24% 不是错位而是两侧一致 | 面板 406（`BuildSummonStructMapWith`）的 `maxhp` = 存档 `MaxHP` + 同一份增量、`hp` = 存档当前值；战斗侧 `unitMaxHP` 吃同一份增量、当前值同为存档值 |
| 3 | 仓库内**已有两个既有测试**锁定这一口径 | `TestStartFightRegistersSummonFabao` 断言 `15,77,iHp,900`；`TestNeidanBattleMods` 断言 `1000/1020` |
| 4 | 按「上限回满」反而会**制造新的不一致** | 面板 24% vs 战斗 100% → 头顶血条与属性面板互相打架；退出战斗归一会让存档出现 `HP > MaxHP` |

**回退动作**：`summon_switch.go`（`registerSummonUnit` 入场回满）与 `fightturn.go`（`exitPlayerFromFight` 退出归一）两处 R-3 改动**全部还原**；现文件内只保留说明口径的注释（`summon_switch.go:409-412`）。

**改为固化正确口径**：新增永久回归 `TestSummonEntryKeepsSaveHPPanelAndBattleSameSource`（内丹 ND01009「气血 +2%」夹具），断言：战斗内上限 `1020`、入场当前血量 `1000`、面板 `maxhp=1020` / `hp=1000`、**面板比例 == 战斗比例**。

**连带更正 R-3 初稿对原审核 C-2 的评价**：初稿称「原审核 C-2 的『C-1 改完即消解』推理不成立」—— **这句话是错的**。原审核的推理成立、结论也成立：C-1 修的正是**钳制上限**（`applyPlan` 回满后 `su.HP = 42106`），满血即等于上报上限，满血灵兽的 `iHpPercent` 确实到达 100（复审 `TestReauditC2FullHealthSummonPercentIs100` 实测通过，见 §4）。R-3 错在把「入场血量保持存档值」当成了 C-2 的第二个成因 —— 「以 24% 血量进入战斗」与「满血灵兽的百分比到不了 100」是**两个不同命题**：前者是既定设计，后者才是缺陷，且已被 C-1 修掉。

**§1.2 的 C-2 行维持「✅ 已修复」不变**；本条仅作废 R-3 自身。

### 7.5 A-1 / A-2：属性加成 13 键并入战斗

**实现方**：并发开发会话（`combat_rules.go` 于 2026-12-09 11:20 改动）。做法是新增 `BattleEquipAttrs(st)`（装备 + 心法**全量**合并，不再按「暴击专用」白名单裁剪），并让 `BattleCritEquipAttrs` 兼容旧名指向它；`baseAttrs` 仍是「存档基础值 + 该增量」。

**本方独立验证**（不复用并发会话的测试夹具，自写 `TestPanelAndBattleShareXinfaBonusKeys`）：心法 12 条基础心法（乾坤 / 刚毅 / 凌波 / 四强 / 四抗 / 紫薇）全部拉满后，11 个非上限键逐个断言**面板值 == 战斗值 == 存档值 + 加成值**，且血蓝上限只加一次（`unitMaxHP = 存档 HPMax + GearHPMax`，存档基础值未被污染）。**PASS**。

**与 C-8 的双算检查**：`GearHPMax` 只被 `unitMaxHP` 的 base 消费；`hpMaxWithMods` 读的是**状态层**增量（`Ctx.StateAttrMods`）与灵兽 `stat_mod`，**不读 `baseAttrs`**，因此 `iHpMax` 不会被算两次。

### 7.6 同步更新的既有测试断言

取整口径变更后，5 处**断言旧截断值**的既有用例必须同步（本轮唯一改动他人测试文件的地方）：

| 文件 | 原断言 | 新断言 |
|---|---|---|
| `fighthandler_internal_test.go:458` | `testHpPct` 用 `remain * 100 / fightEnemyHP` | 改走 `battlePct(remain, fightEnemyHP)` |
| `fighteffect_internal_test.go:54` | `p.Value != 91` | `p.Value != battlePct(5000-407, 5000)`（=92） |
| `fightturn_internal_test.go:699` | `g.Percents[0].Value != 97` | `!= battlePct(5000-123, fightEnemyHP)`（=98） |
| `fightturn_internal_test.go:964` | `!= 97 || != 95` | `!= battlePct(5000-123, …) / battlePct(5000-223, …)`（=98/96） |
| `xk_161_163_test.go:438` | `wantPct := remain * 100 / 5000` | `wantPct := battlePct(remain, 5000)` |

### 7.7 本轮新增的永久回归测试

新增 `E:\封神2\fs2_server\fight_pct_caliber_internal_test.go`（按仓库 `*_internal_test.go` 约定，**非临时文件**）：

| 用例 | 锁定 |
|---|---|
| `TestBattlePctTable` | `battlePct` 的取整 / 钳位口径表（含 2/3 → 67、四舍五入 vs 截断的差异） |
| `TestBattlePctNoInt32Overflow` | 旧写法在 `hp=30000000` 时回绕成负数并被钳成 0（R-1 的原始成因） |
| `TestOpenFrameAndDamageFrameSamePercent` | 同一血量在开战帧与伤害帧必须算出同一百分比 |
| `TestPanelAndBattleShareXinfaBonusKeys` | A-1/A-2：11 个加成键面板 == 战斗；血蓝上限只加一次；存档不被污染 |
| `TestSummonEntryKeepsSaveHPPanelAndBattleSameSource` | 灵兽入场**保持存档血量**（上限涨了不回血）；面板 406 与战斗 `unitMaxHP` 同源，比例一致（§7.4） |



