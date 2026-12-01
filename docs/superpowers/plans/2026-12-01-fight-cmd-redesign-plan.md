# 战斗指令引擎重构 · 执行计划

- 日期：2026-12-01
- 设计依据：`docs/superpowers/specs/2026-12-01-fight-cmd-redesign.md`（已批准）
- 执行方式：每任务一个实现子代理 + 规格评审 + 质量评审（subagent-driven-development）
- 分支：feature/go-content-chain（继续）
- 纪律：不做超出设计范围的事；范围外发现只记录不顺手修

## 现状基线（写计划时核对）

- `fightflow.go`：BuildFightMsg/buildFightMsgString/StartFight(89)/HandleFightCmd(185)/enemyTurn(270)/FinishFight(298)/calcDamage(327)/pickSkillID(359)
- `fightbuilder/builder.go`：WireBuilder 全套（Cast/Damage/Heal/Mana/Percent/Addon/ClearAddon/Die/Quit/Escape/Build）+ W1-W7 守卫 + builder_test.go 已锁定契约
- `fight.go`：FightState{Participants/TurnOrder/ActiveTurn/Bout} + OnBoutEnd/ResetForNextBout/MergeTurnCommand
- `skills_data.go`：SkillData（Formula/Need/CD/School/Passive/AOE/Target）+ LoadSkillData + DamageFormula，数据 embed/data/skills_data.json（444 条 7 位 id）
- 测试：test/fight_test.go（EvalExpr/MergeTurnCommand/BoutEndOnlyOnce）、test/skills_data_test.go
- 注意区分：Go 侧 skills_data.json（公式表，无 effects 数组）≠ Python 侧 fs2_emu_dev/data/skills.json（引擎配置，含 effects 20 类）。§4.7 的效果闸用后者做扫描源，M5 才合并。

## 任务清单

### Phase 0 · 基线修复（小，先清障）

- [x] **T0.1 修 StartFight 的 66 bug**（设计 §2.3）✅ d100192（含独立 6,uid 恢复，Python 基线 stub_login.py:2528 有据；评审 Approved）
  - 文件：`fightflow.go` StartFight
  - 内容：`"66,uid,6,uid"` 把 6 混进 fighter_id 列表 → 只发真实 fighter_id 列表
  - 验证：新单测断言 66 命令逗号分割后每个字段都是已登记 fighter_id；`go test ./test/ -count=1` 无新增红

- [x] **T0.2 FinishFight 收场口径对齐**（设计 §3.4）✅ FinishFight 增 win 参数，仅胜利计斩妖；三路径共用单测锁定（含"战斗立即结束"不含 61、回满血蓝、回场景、Finishing 幂等）
  - 文件：`fightflow.go` FinishFight
  - 内容：统一只发"战斗立即结束"（UTF-8 字符串原文，不发 61——互斥）；回满血蓝、回原场景；仅胜利且斩妖战计数
  - 验证：单测断言输出含"战斗立即结束"且不含 61；逃跑/失败/胜利三路径共用

### Phase 1 · 解析层（设计 §3.1）

- [x] **T1.1 新建 fightcmd.go：parseFightCmd** ✅ 603d3c3
  - 文件：`fightcmd.go`（新）、`test/fightcmd_test.go`（新）
  - 内容：`[i32 op_id][u32-len str cmd][str skill_id][str force][str order]` 解析；Action 十值白名单 {attack,skill,defense,item,auto,escape,hold,summon,fabao,catch}；畸形包返回 ok=false；未知命令忽略+日志
  - 验证（TDD）：合法包/短包/超长长度前缀/白名单外 cmd/非 UTF-8 各一条用例；红→绿

- [x] **T1.2 HandleFightCmd 接线 + 删除旧瞎扫路径** ✅ e2eb20a+919faa3（补拒包日志）
  - 文件：`fightflow.go`（HandleFightCmd 185-267、删 pickSkillID 359-行末）
  - 内容：HandleFightCmd 改用 parseFightCmd；解析失败直接 return；删除 pickSkillID 与 calcDamage 中按 i32 瞎扫的旧逻辑（calcDamage 若仍被引用则保留函数本身）
  - 验证：`go build ./...` + `go vet ./...`；现有测试不红；grep 确认 pickSkillID 无残留引用

### Phase 2 · IR + composer + 数据 + 解码 oracle（设计 §4.1/4.5/4.6、附录 A）

- [x] **T2.1 CastPlan / ActionGroup / TurnCtx / 单位表** ✅ c1cef11+5883798（删 Turn 分叉字段；双评审通过）
  - 文件：`fightplan.go`（新）
  - 内容：CastPlan{CasterID,SkillID,Force,Order,Groups}、ActionGroup{Hits,Rows,Percents,Addons,Dies,Quits,Escapes}、TurnCtx（回合上下文：单位表/Flags/Linger 注册口）、UnitType 枚举（UnitHero/UnitSummon/UnitFabao/UnitEnemy）+ 单位登记接口（62/64 添加时登记）
  - 验证：编译通过；单测：62 添加战士后 UnitType 可查

- [x] **T2.3 导出客户端资源表**（先于 T2.2，composer 断言依赖它）✅ a41a825（759/217 条抽验一致；双评审通过）
  - 文件：`fs2_emu_dev/tools/export_fight_tables.py`（新一次性脚本）、`embed/data/client_skill.json`、`embed/data/fight_status.json`（产物）、`test/fight_tables_test.go`（新）
  - 内容：解析 `E:\封神2\_offline\exported\data\info\skill\client_skill.lua.dec`（skill_effect/effect_type/skill_type）与 `data\info\info_fight_status.lua.dec`（addon_id 清单）→ JSON；Go 侧 LoadFightTables（仿 LoadSkillData 的 FromFS 模式）
  - 验证：加载单测 + 锚点断言：1110101∈client_skill 且 skill_effect="11101"；die/seal/xuli∈fight_status

- [x] **T2.2 composer：CastPlan → WireBuilder 命令流** ✅ 3bbf282+cbe6986（Hits-only 响亮失败；双评审通过）
  - 文件：`fightplan.go`（compose 函数）或独立 `fightcomposer.go`
  - 内容：每个 CastPlan → 一条 7…8 消息（内部 1…2 组，组内行按 P11 顺序铺）；Dies 与负伤害/3受击/15血条0 的同组三条件由 composer 保证；SkillID∈client_skill、AddonID∈fight_status 违规即 error（不发脏流）；handler 不允许直接拼字节
  - 验证：表驱动单测——单组伤害/多组连击/带死亡/带逃跑各一条，断言命令序列与 P10/P11 顺序；违规 SkillID/addon 返回 error

- [x] **T2.4 解码回环 oracle**（§4.7-B，验收硬项）✅ 2b6c855+b8f6793+80d911c（33 命令映射逐分支核对；8 反例+盲区断言；双评审通过）
  - 文件：`fightdecoder_test.go`（根包 internal test，或 `fightdecoder.go` + 测试）
  - 内容：移植客户端 fight_protocol.lua.dec 的字符串解析规则（数字 id→命令名、7/8 消息边界、1/2 组边界、cur_action 窗口语义）约 200 行；测试：composer 输出 → 解码 → 与原 CastPlan 意图逐项比对（谁施法/谁掉血多少/谁死亡/谁逃跑）
  - 验证：对 T2.2 全部表驱动用例跑回环，全绿；后续每个 handler 测试复用此 oracle

### Phase 3 · handler 注册表 + 四个真 handler（设计 §4.2/4.3、§3.2）

- [x] **T3.1 ActionHandler 接口 + 注册表 + holdHandler** ✅ 5e4f23a（fabao 同占位，T3.3 替换+防呆断言；规格评审通过）
  - 文件：`fighthandler.go`（新）
  - 内容：`Resolve(ctx,cmd) ([]CastPlan,error)` 接口；注册表十键齐全（fabao 复用 skillHandler，auto 复用 hold）；hold/item/summon/catch 空过（返回零 CastPlan + 日志），summon/catch 留 TODO(M5)
  - 验证：单测——hold 收到后无 CastPlan、回合照常推进

- [x] **T3.2 attackHandler** ✅ ad353fb+2cfe3fb（血条 int64 防回绕；force 语义三方闭环核验；双评审通过）
  - 文件：`fighthandler.go`
  - 内容：伤害 = `Attrs["iAttack"]`（含浮动 ±10%？——不加浮动，固定值先跑通，浮动属调参）；13 用 1110101；目标 = cmd.Force/Order 换算 fighter_id（寻址函数进 TurnCtx）
  - 验证：单测——CastPlan.SkillID=="1110101"、有负 4 行 + 15 iHpPercent 行；oracle 回环通过

- [x] **T3.3 skillHandler（hero 路由）** ✅ 7f06411（接手完成：表外回退 defense/CD 防续杯/扣蓝/#k 补壳求值/fabao 双重防呆/oracle 回环；双评审通过；打磨项归 T4.3：死分支/grade 口径合一/补用例）
  - 文件：`fighthandler.go`
  - 内容：UnitType 路由骨架（hero 走 skills_data.json；summon/fabao 目前返回"未接入"error——M5 填）；校验 skillID∈玩家技能表（否则按 defense 处理）；CD 检查；扣蓝（Need 公式 EvalExpr）+ 组内 15 iMpPercent；命中后 42,uid,skill,cd（在 composer 之外、20 之前由回合引擎发——见 T4.3）
  - 验证：单测——合法技能产出公式伤害流（EvalExpr 已有）；无效技能回退 defense；CD 中拒绝（发 43 提示？——按现实现核对，不确定处参考现有 fightflow 行为）；oracle 回环通过；**fabao 防呆（T3.1 评审要求）：断言注册表 fabao 键类型为 skillHandler**（替换 stubHandler 时同步替换并加测试）

- [x] **T3.4 defenseHandler + escapeHandler** ✅ 35d38d5（escape 内置键三链证据；两处偏离均判定优于指示；双评审通过；逃跑接线注释澄清归 T3.3/T4.2）
  - 文件：`figthandler.go`（同一文件，注意拼写 fighthandler.go）
  - 内容：defense→ctx 置本回合免伤标志，敌方伤害减半（enemyTurn 读）；escape→动作组内 83,uid + 触发 FinishFight（不记斩妖）
  - 验证：单测——防御后 enemyTurn 伤害减半；逃跑后收到 83 与收场包；oracle 回环通过

### Phase 4 · 回合引擎（设计 §4.4、§3.3、§4.7③）

- [x] **T4.1 操作者队列** ✅ 213c71a（tryCompleteTurn 原子取走防双重结算；TurnSeq 世代号防 timer 竞态；op_id=fighter_id 契约三方核验；双评审通过；竞态窗口注释/20 缺失兜底/锁合并归 T4.2）
  - 文件：`fightflow.go`（或新 `fightturn.go`）
  - 内容：66 列表 = 玩家 + 存活参战灵兽（**读 Flags，被控单位不在列表**）；每收到 325 校验 op∈本回合列表 → 缓存 → 发 6,op；集齐全部操作者或 30s 超时（超时者按 defense 兜底）才结算，顺序按 66 列表
  - 验证：单测——玩家+灵兽两条 325 才结算；灵兽超时被 defense 兜底；被控单位不出现在 66

- [x] **T4.2 回合结算重构：玩家动作 + 敌方逐怪** ✅ 0f34d3d（敌方走 CastPlan+composer 统一出口；20 统一末尾发；markDies 推演无缝隙；calcDamage/settleFightCmd/旧 enemyTurn 删除；双评审通过）
  - 文件：`fightturn.go`（新，替换 enemyTurn 旧实现）
  - 内容：按 66 顺序执行各操作者 CastPlan（各一条 7…8）→ 敌方**每只活怪独立一条** 7…8（骨架见设计 §3.3：7,1110103/11/12/1/13/3/4/15/2/8；伤害 500×0.9~1.1 浮动；玩家防御减半）→ 玩家死亡：同组追加 50,die+82 → 失败收场；敌方全灭 → 胜利收场
  - 验证：单测——五只怪产生五条独立施法消息（casterID 各异）；玩家死亡断言同组三条件 + 失败收场；全部走 oracle 回环

- [x] **T4.3 收尾序列 + CD** ✅ c502d85+cb45be0（43=物品CD 笔误查证勘误；42 只发本回合登记项取递减后值；undoSetCD 组流失败 CD 全回滚；六项待办全收口；双评审通过）
  - 文件：`fightturn.go`
  - 内容：17 → 20 → 服务端 CD 表递减 + 42/43 CD 包在 20 之后 → 18(next)/19/16,60 续场；战斗结束走 T0.2 的 FinishFight
  - 验证：单测——一回合完整序列快照（开场→动作→敌方→17→20→CD→续场）；20 全回合仅一次；技能使用后下回合 CD 可用性正确

- [x] **T4.4 效果闸①：applyEffect 穷尽 switch** ✅ e266d44+9915bd2（20 类型全实证出现；6 真实映射+14 sentinel；ErrUnknownEffectType 类型化 default 闸；双评审通过）
  - 文件：`fighteffect.go`（新）
  - 内容：20 种效果类型 switch + default 报错（错误信息含技能 id）；每类型产出 ActionGroup 行 + 引擎登记（本任务只装骨架：damage/heal/dot/buff/debuff/control 五类真实映射，其余十五类映射到"预留模板"占位行——M5 逐类充实）
  - 验证：**扫描测试**——读 fs2_emu_dev/data/skills.json（测试期路径引用，非 embed），收集实际出现的类型集合，断言全部被 switch 覆盖、无 default 触发

- [x] **T4.5 效果闸②：manifest 覆盖断言** ✅ 27df702+ef38352（planCovers 六类判定规则；漏效果演示红→绿固化；fixture 修正对齐真实数据 143010/132060+合成 990001 声明；双评审通过）
  - 文件：`test/fighteffect_test.go`
  - 内容：fixture 技能（多效果组合：伤害+控制 / 伤害+dot / 治疗+驱散）渲染 CastPlan，逐声明效果断言行存在（planCovers 函数）
  - 验证：红→绿：先写一个故意漏效果的假 handler 确认测试能抓住，再删

- [x] **T4.6 效果闸③：LingerRegistry + 控制_flags** ✅ 70ecd82+47e5a77（tick 勘误回合尾——基线 stub_login.py:6703 实证；50 续期行补行；control 走 LingerTick 到期 51+ClearFlag；Phase 4 全部闭环；双评审通过）
  - 文件：`fighteffect.go` / `fightturn.go`
  - 内容：dot→Linger 登记，回合头统一 tick（4 负值+15 血条，走同一 composer），回合数尽发 51；control/taunt/interrupt→UnitState.Flags 登记，66 列表生成时排除
  - 验证：单测——打一回合中毒→断言下回合开头 tick 包；被控单位下回合 66 不含它；dot 到期自动 51

### Phase 5 · 工具（设计 §4.8）

- [x] **T5.1 fsreplay 工具** ✅ 9fac35a+3ccc340（spike 超预期：leonink=7 字节循环 XOR 实证，replay/ 已有 23 份真机样本全可解密；合成样本走真实 builder 产流；双评审通过）
  - 文件：`cmd/fsreplay/main.go`（新）
  - 内容：leonink 解密（算法按 win32.SaveToFile 语义推断 + 客户端 LoadFromFile 对称实现，实现时先 spike 验证密钥用法）→ "FSRE;"头解析 → 分号切分 → 按回合结束分桶 → 摘要输出（消息类型+参数骨架）
  - 验证：合成样本测试（用 composer 输出按 .fsrep 格式打包成测试文件 → 工具解析 → 与输入一致）；真机产生首份自有录像后人工验证（联调期事项）

### Phase 6 · 收尾

- [x] **T6.1 全量回归 + 格式** ✅ build/vet/根包+test+fsreplay 三套测试全绿；gofmt 本次任务文件干净（proto/* 等为更早期遗留债务不在本计划范围）
  - `go build ./... && go vet ./... && go test ./... -count=1`（存量已知失败：TestOutFramesAreEncoded/TestConcurrentDownlinkNoInterleave/TestHandshakeLoopback——TempDir 竞态，不计入）；`gofmt -l` 为空
- [ ] **T6.2 真机验收清单**（用户执行，联调时逐项勾）
  - 普攻打怪有挥砍动画、指定目标倒地消失；五只怪轮流出手；防御减伤；逃跑能退场；技能有 CD/耗蓝；开 fightreplay=1 录像可用 fsreplay 解析

## 依赖关系

T0.1/T0.2 → T1.2 →（T2.1, T2.3）→ T2.2 → T2.4 → T3.x →（T4.1→T4.2→T4.3）→（T4.4→T4.5→T4.6）→ T5.1 → T6.x
T3.x 内部可并行（不同 handler 独立文件区）；T2.4 是 T3/T4 所有测试的共用 oracle，必须先落。

## 明确不做（本轮）

- 宠物/法宝/物品/捕捉的完整实现（M5 数据接入后按同一链路补 handler）
- on_death 嵌套触发的真实数据测试（M5；本轮只留递归接口）
- golden 跨语言对照夹具（M5 既定项目，本计划不重复）
- 审核报告里其余 P1（摆摊/交易/双登录等）——不在本设计范围
