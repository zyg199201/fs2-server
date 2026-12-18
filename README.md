# fs2_server —— 《封神2》Go 服务端

## 构建与运行

```powershell
# 构建单文件可执行（输出到仓库根目录 fs2_server.exe）
powershell -ExecutionPolicy Bypass -File scripts\build.ps1

# 启动（读取当前目录 server.ini，运行期数据在 players/ accounts/ logs/）
powershell -ExecutionPolicy Bypass -File scripts\server_bg.ps1

# 压测（只走 127.0.0.1:29800，不碰 19800）
powershell -ExecutionPolicy Bypass -File scripts\loadtest.ps1

# 工程规范自检
powershell -ExecutionPolicy Bypass -File scripts\check.ps1
```

测试：

```powershell
go test .                 # 根包（业务域仍在分阶段迁移，测试与生产代码暂同目录）
go test ./internal/...    # 低层协议/资源/配置与已拆出的业务配置包
go test ./test            # 集成与黄金测试
```

## 目录导航

```text
cmd/
  fs2server/    正式服务端入口（main.go 负责接线与注入 dispatch）
  ops/          运维/数据修复工具（addyuanbao、dumpstate、setpasswd 等）
  dev/          开发调试工具（fsreplay、questgen）
internal/
  protocol/     握手、RC4、分帧、RPC 编解码（原 proto/）
  questgen/     任务配置生成（原 questgen/）
  fightbuilder/ 战斗序列构建与校验（原 fightbuilder/）
  assets/       go:embed 内嵌资源（embed/ 目录、GM 页面字节 assets.GmIndexHTML/GmPageHTML；通过 assets.EmbedAll 读取）
  config/       server.ini 读写、属性名映射、状态名映射（LoadConfig、PropNameToID、StatusWireKey）
  bag/          物品元数据/价格/分类键/背包规则/礼包奖励加载（ItemMetaOf、ItemPrice、BagRule、GiftRewardsFor）
  quest/        新手/成就等任务配置加载（NewbieStageCfgByNo、AchievementConfigs 等）
  fabao/        法宝配置加载（FabaoConfigs、FabaoConfigByTypeID）
  neidan/       内丹配置与随机规则（NeidanItem、NeidanLevelAttrs、NeidanRollTypeAtStep）
  zhenfa/       法阵配置加载（FazhenConfigAt、FazhenActivityLoot、FazhenPropRange）
  dungeon/      玄关与波次副本配置（LoadXuanGuanConfig、GetXuanGuanLevel、WaveDungeonForActivity）
  world/        飞行器配置加载（FlyItemConfigs、FlyItemConfigByType）
  activity/     活动配置与活动商店（ActivityByID、ActivityGoodsList 等）
  shajie/       杀劫副本数据与选中项（LoadShajieQuestData、LoadShajieRewardData、ShajieSelectionManager 等）
  auth/         账号认证辅助（密码校验、MD5 摘要、UMS 解析）
  equip/        装备静态配置/规则/成长/宝石/收集与旧版装备（NewEquipConfigByKey、EquipRules、LoadEquipRules 等）
  fight/        战斗基础类型与战斗表（FightState、FightTables、LoadFightTables）
  skill/        技能公式数据与表达式求值（SkillDataFile、LoadSkillData、EffectDef、EvalExpr）
  social/       聊天禁言/敏感词过滤（ForbidFilter、LoadForbidFilter）
  summon/       召唤兽属性/经验表/兽笼配置（SummonProp、SummonNextExp 等）
  validate/     服务端权威层统一参数严格校验（ArgCount、Int32、Uint64、String、Map、Field*、Enum）
  gateway/      请求守卫（按 (uid,op,seq) 去重、无序号高风险操作玩家维度短时防抖）
  gm/           GM 口令唯一鉴权入口（X-GM-Token 常量时间比较、随机口令生成）
scripts/        构建、启动、压测、规范自检
test/           集成/黄金测试与夹具；test/loadtest 为压测客户端
根目录 *.go     业务域代码；Manager/Service 拆分中（已拆出 NewbieService、EscortService、ChengtangService、GMService、
                QuestService、XuanGuanService、ShajieService、LoginService、FightService、NPCService、MailService、
                ActivityService、SummonService、FabaoService、TransportService，入口分别为 Server.newbie() / escort() /
                Chengtang() / GM() / Quest() / XuanGuan() / Shajie() / Login() / Fight() / NPC() / Mail() / Activity() /
                Summon() / Fabao() / Transport()，Service 通过嵌入 *Server 访问运行时）
```

## 工程规则（摘要）

完整规则与整改方案见 `docs/服务端代码结构与工程规则整改方案-2026-12-16.md`：

- 命名：`<域>_<子域>_<职责>.go`；禁止 `util/common/helper` 包与 `tmp_*` 临时文件。
- 反 God 类：单文件 ≤ 800 行、单类型方法 ≤ 50、`Server` 不得新增业务方法。
- 测试：`test/` 只放黑盒/集成测试；白盒测试随包同目录 `_test.go`。
- 服务端权威：客户端输入不可信；身份取自会话；数值服务端计算；一次性奖励幂等防重；GM 必须鉴权审计。