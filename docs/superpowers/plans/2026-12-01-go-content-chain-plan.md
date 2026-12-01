# Go 内容链补齐执行计划

- 日期：2026-12-01
- 设计依据：`docs/superpowers/specs/2026-12-01-go-content-chain-design.md`（已批准）
- 约定：每个任务 2-5 分钟粒度可执行，注明文件路径与验证方法；验证命令统一在 `E:\封神2\fs2_server` 下执行；每完成一个任务跑一次 `go build ./... && go vet ./...`，里程碑收尾跑 `go test -count=1 ./...`

## M1 基建修复（先行）

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 1.1 | `os.IsNotExist` → `errors.Is(err, fs.ErrNotExist)`，首启自动生成默认 server.ini（addr=0.0.0.0:19800 仅首启默认，注释标注撞端口风险） | `cmd/fs2server/main.go` | 空目录运行 exe → 自动生成 server.ini 并正常监听 |
| 1.2 | doHello 保留粘包尾随字节：`sess.buf = sess.buf[8+total:]` | `server.go` | 新增测试：hello 两块 + verify(60) 帧粘在同一 TCP 段 → 登录链路继续（`test/server_test.go`） |
| 1.3 | 心跳：注册 1040 → 回 1039（按 rpc.cfg function_name 注册，与现有 dispatch 风格一致）；316 保持不回 | `login.go` 或 handlers | 单测：发 1040 收到 1039 |
| 1.4 | 账号持久化：ensureAccount / fast_register 写盘（沿用 msgpack 存档目录方案，新增 accounts 存档文件），启动时加载 | `login.go`、`storage.go` | 单测：注册 → 重建 Server 实例 → 账号仍在；重启后 verify 直接通过 |
| 1.5 | logout 存档竞态修复（兼 P1-5）：SavePlayer 移入 actor goroutine 执行（实装 SaveMsg：actor 内序列化+落盘，完成后 ack），logout 等待 ack 后再关连接 | `actor.go`、`login.go`、`server.go` | `go test -race -count=1 ./...` 不再出现 TempDir unlinkat 失败 |
| 1.6 | gofmt 全仓（15 个文件） | 全仓 | `gofmt -l` 为空 |

## M2 登录链路补齐（含存档迁移校正）

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 2.1 | PlayerState 增加 scene_id/pos_x/pos_y 字段 + msgpack 兼容（旧档缺字段零值兜底） | `state.go` | 单测：旧格式存档可加载 |
| 2.2 | 移植 ICON_TO_SCHOOL 六门派反查 + 按门派初始技能表（_skills_for_school） | `login.go`（新文件 school.go 更佳） | 单测：六门派 icon → 门派 id/性别，技能组与 Python 一致 |
| 2.3 | pid=66 new_uid 真实建号：读参 → 反查门派 → 生成技能 → 建 PlayerState 落盘 → 回 271 + 重推 273 | `login.go` | 单测：new_uid 后 uid_list 含新角色；重启后仍在 |
| 2.4 | migrate.go 补 scene_id/pos_x/pos_y 列映射 | `migrate.go` | 迁移测试库 → 新字段有值 |
| 2.5 | 运行期校正移植：境界校正（jingjie_by_level）、宠物 grade/jingjie 回填、skills JSON 恢复、shortcuts 分档 | `login.go`（校正逻辑独立成 correct.go） | 单测：构造脏存档 → 进图校正后落盘 |
| 2.6 | pid=64 进图全量下发（按 stub_login.py:7920-8250 逐帧对齐）：270/28/284/290/+600ms/17/406/497/293/471/467/482/82/NPC 推送/495/491/300/472，不推 29 | `login.go`（sendEnterGame 重写） | 回环测试断言帧序列（顺序 + pid + 关键字段） |
| 2.7 | 宠物栏 406：宠物存档结构 + summon_info 构造（数据接入留 M5，先用存档数据发空/已有宠物） | `login.go`、`state.go` | 单测：带宠物存档 → 406 帧含宠物 |
| 2.8 | 里程碑验收：真机建号进图，技能栏/属性/任务可见；Python 老角色迁移进图无异常 | — | 手工 + 回归测试 |

## M3 场景内容

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 3.1 | npcs.json 加载（embed）+ SCENE_NPCS_BY_SCENE 索引 + npc_entity_id | 新 `npcs.go` | 单测：276 NPC / 40 场景加载一致 |
| 3.2 | push_scene_npcs 移植（add_npc(16) + name_title_color(21) 金名，先 push_self_player） | `scene.go` / `login.go` | 回环测试：进图收到 NPC 帧序列 |
| 3.3 | NPC 菜单：36 → build_menu(326)，331 → 十类动作分派骨架（teleport/talk/quest 先通，fight 类 M4 接） | 新 `handlers/npc_menu.go` | 单测：点击 → 菜单 → 每类动作触发对应回调 |
| 3.4 | 修 P2-1：登录路径自动注册缺失场景；聊天丢弃分支补日志 | `world.go`、`login.go`、`handlers/chat.go` | 单测：登录后 SceneOf(uid) 非 nil |
| 3.5 | 移动接线：37/498 → Scene.OnMove → BroadcastMove 补齐；坐标落库 | `scene.go`、`handlers/scene.go` | 单测：移动后同场景其他 actor 收到广播 |
| 3.6 | TELEPORT_DESTS 传送表 + 传送后重推 NPC/玩家 | `npcs.go` | 单测：菜单传送 → 场景切换 + 重推 |

## M4 战斗框架

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 4.1 | WireBuilder 移植（命令流构造：单目标/群体回合，19/20 唯一、15 位置、负数伤害、GBK/UTF-8） | 新 `fightbuilder/` 包 | 移植 test_wire_builder.py 的 20+ 断言为 Go 单测 |
| 4.2 | fight_seq_check S/K/P/T/I 规则校验器移植（测试守卫） | `fightbuilder/` 包 | 移植 test_fight_seq_check.py 的 40+ 断言 |
| 4.3 | 四入口移植：_start_fight / _fight_do_turn / _fight_round_tail / _finish_fight | 新 `fightflow.go` | 单测：开战 → 指令 → 回合推进 → 结束，回合号唯一递增 |
| 4.4 | 敌方阵容：随机 3~6 只、十字站位、900001 基 id、info_enemy_picture 导出 JSON 接入 | `fightflow.go`、embed | 单测：阵容/站位帧正确 |
| 4.5 | 325 指令接线：玩家+灵兽收齐再结算、30s/300s 兜底、蓄力延后 | `handlers/fight.go` | 单测：双指令乱序到达 → 按玩家→灵兽→收尾顺序 |
| 4.6 | 斩妖任务闭环：_spawn_zhanmo_monster / _zhanmo_track / _on_zhanmo_win / 杀 5 提交 | `fightflow.go`、任务模块 | 单测：杀怪计数 → 提交校验 |
| 4.7 | 里程碑验收：真机打一场斩妖战斗并获胜回城 | — | 手工 |

## M5 技能全量接入新引擎（全量配置化）

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 5.1 | D1 导出脚本：info_skill_config.lua.dec + skills.json + skill_overrides.json → 全量 473 条 Go 版 skills.json（Python 侧 tools 下一次性脚本） | `fs2_emu_dev/tools/export_skills_go.py` | 输出 JSON 计数 = 473，字段齐全 |
| 5.2 | 公式引擎补齐：幂 `^`、一元负号、`#k(iGrade)` 注入 | `skill_engine.go` | 单测：覆盖含 ^ / 负号 / #k 的公式样例 |
| 5.3 | 17 类效果执行器 + skill_mechanics 移植为引擎通用效果层 | 新 `skilleffects/` 包 | 每类效果单测 |
| 5.4 | 三系门派分支接入效果库（西昆仑 XK_ADDON_KEY/_xk_tick、九黎资源、镇国府怒气） | `skilleffects/` 包 | 单测：每系代表技能回合输出 |
| 5.5 | 状态系统：50/51/52、破甲叠层(上限5)、激怒、灵魂骷髅 | `skilleffects/` 包 | 单测 |
| 5.6 | 宠物参战：_pet_do_turn、117 宠物 JSON、蓄力延后 | `fightflow.go` | 单测 |
| 5.7 | golden 夹具：Python dump 工具（MockS 扩展驱动 _fight_do_turn 全链路）→ 期望值 JSON | `fs2_emu_dev/tools/dump_golden.py` | 473 条期望值生成 |
| 5.8 | Go golden 测试：逐技能比对伤害序列/命令流字节/CD/耗蓝 | `test/skills_golden_test.go` | 473/473 全绿 |
| 5.9 | 里程碑验收：Go 无双轨残留；Python 战斗回归规则 Go 侧全过 | — | 全量测试 |

## M6 加固与打包交付

| # | 任务 | 文件 | 验证 |
|---|---|---|---|
| 6.1 | P1-1 摆摊买家扣款 + 失败回滚 listing | `stall.go` | 单测断言买家 cash 减少 |
| 6.2 | P1-2 交易现金下溢防护（结算校验或按实际扣） | `trade.go` | 单测：现金不足 → 回滚 |
| 6.3 | P1-3 Scene 加 sync.RWMutex | `scene.go` | `-race` 下并发进出+广播无 race |
| 6.4 | P1-4 actor 退出不 close channel（方案 a） | `actor.go` | 单测：广播时目标下线不 panic |
| 6.5 | P1-6 双登录踢线：spawnActor 前查在线表，命中则踢旧连接 | `login.go` | 单测：同 uid 二次登录旧 actor 收 KickMsg |
| 6.6 | P1-8 投票参数下标改 argInt32(args,1) + handler 级测试 | `handlers/vote.go`、`test/vote_test.go` | 拒绝(vote=-1)不再记确认 |
| 6.7 | P2 批量：843 下标、Respond trade_id、uint64 价格入口校验 | `handlers/stall.go`、`trade.go`、`stall.go` | 各补单测 |
| 6.8 | 全仓 `-race -count=1` 全绿 + gofmt 门禁 | — | CI 级验证 |
| 6.9 | 打包：build.ps1 单 exe（数据全 embed）+ 外置 data/ 覆盖支持 + 首启生成配置 | `build.ps1`、`config.go` | 拷贝 exe 到空目录双击运行完整验收路径 |
| 6.10 | 最终验收：真机 M2/M4 验收路径 + 任意目录运行 | — | 手工 |
