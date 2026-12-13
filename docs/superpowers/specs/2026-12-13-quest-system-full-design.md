# 任务系统全量接入设计

日期：2026-12-13
范围：`fs2_server` 服务端任务系统（含内容生产流水线）
状态：待批准

## 0. 一句话

把现在「引擎骨架 + 110 条手写内容」的状态，改造成「一套数据驱动引擎 + 1697 条任务全部可接可交可追踪」的状态，玩家的主线、日常、支线、活动、副本任务在同一套框架里跑通。

## 1. 意图

### 1.1 目标体验

玩家建号后从灵山出世开始，按原版节奏一路做到四章末；每一环任务都能在任务面板里看到正确的章节归属和奖励，追踪栏指得出目标，点击能自动寻路，给错了能放弃，交任务有奖励面板；日常任务按天/周重置，次数上限真实生效；支线和活动任务不卡死。

判断标准不是「面板里能点接受」，而是「新档 1 级到四章末，全程不碰 GM，能走完」。

### 1.2 现状（代码实证）

| 项 | 数字 | 位置 |
|---|---|---|
| 客户端任务总数 | 1697 条 / 40 场景 / 276 NPC | `fs2_emu_dev/data/tasks.json`、`embed/data/npcs.json` |
| 主线条目 | 750 条，按（章回 + 任务名）去重后 **323 个唯一节点**，分布在 17 个章回、4 章 | 同上 |
| 服务端已实现 | 约 110 条 ≈ 6.5% | 见下表 |
| 序章任务链 | 17 环全通 | `newbie_quest.go` + `embed/data/newbie_quest.json` |
| 通用 QuestEngine | 51 个节点 `jq_newM015–M070`，其中 39 条是单步 `talk_npc` 空配置 | `embed/data/quest_config.json` |
| 独立玩法 | 斩妖 1 条、万兽鼎 4 条、护送 5 品质 + 星灵、杀劫 2 个副本（午门法场 9 节点 / 东海 14 节点） | `quest.go` / `wanshou_quest.go` / `escort.go` / `shajie_*` |
| 事件钩子 | 5 个：`QuestOnFightWin` / `QuestOnSceneEnter` / `QuestOnMove` / `QuestOnNpcDialog` / `QuestOnItemGain` | `quest_hooks.go` |
| 已接任务协议 | 467 add / 468 choose_item / 469 del / 470 finish / 471 mission_info / 472 login_finish / 473 accept_panel / 474 finish_panel / 481 start_story / 482 track_desc / 485 end_story / 488 try_accept / 489 try_finish | `login.go` + `entergame.go` |
| 活动次数 | 897/882 已实现，103 条活动里 5 条有真实计数 | `activity_daily.go` / `activity_config.go` |

### 1.3 现在跑不动的地方（按严重度）

**S1 单任务槽。** `ActiveQuestID` + 单份 `QuestStepIndex/QuestProgress/QuestDoneFlags`（`state.go:182-186`）。主线之外的任务只能塞进单字段 `QuestID`，两条并行就互相踩状态。支线一开、主线就断。

**S2 假兜底。** `quest.go:51-54`：非 `jq_new` 前缀的任务，`HandleAcceptMission` 只记 `QuestID`，再发一句「到安阳各处走走」的假追踪。玩家接了 `cg_`/`zj_`/`hd_` 任务后永远完成不了，也交不掉——这是体验上最伤的一条，149+76+192 条任务全是这个下场。

**S3 471 覆盖奖励。** `refreshQuestTrack` 每环都发 471，且类别写死「【一章一回】商纣无道民生怨」。客户端 `rpc_client_mission_info`（`net/task.lua.dec`）收到后重建条目，把 `任务经验奖励/任务金钱奖励` 置 0。结果：面板里所有任务奖励显示 0、四章之后的任务章节归属全错。

**S4 配置是占位。** 51 条全 `level_req=1`；奖励经验统一 4500–5000，而客户端表里 `jq_newM015` 是 45、`jq_newM018` 是 170；`travel` 坐标是 `1001 (180,90)` 这类猜值；`jq_newM022–M026` 缺失，链从 M021 直接跳到 M027；链尾停在 M070。

**S5 协议缺口。** 483 放弃任务、487 面板寻路、475 剧情歌词、477 奖励面板、876/878 限时倒计时都没接。任务面板的「放弃」按钮和「点击目标寻路」现在是无响应。

**S6 序章与主线 id 双轨。** 序章用 `newbie_jqM001–M017`（客户端表里任务名/类别为空，靠 471 补），主线客户端标准 id 是 `jq_newM001–M070`。序章跑完后 `QuestAutoAcceptAfterNewbie` 直接跳 `jq_newM015`，`jq_newM001–M014` 的剧情节点（接引使者、灵兽开启、百花谷、装备开启）从未以客户端 id 播过，功能解锁表 `info_task_step` 里挂在 `jq_newM002/M003/M009` 上的 UI 解锁也就没触发。

### 1.4 内容侧的真实数据底账

客户端任务表（`embed/mission/*.lua.dec` 的 `const_task_table`）只有展示字段：任务名、任务类别、任务背景、任务歌词、任务描述、任务奖励、任务区域（几乎全空，只有 `tpl_test` 有坐标）、客户端任务指引。**没有接交 NPC、没有目标条件、没有坐标。**

可用的辅助表（以前没用上的）：

| 表 | 条数 | 能给什么 |
|---|---|---|
| `embed/info/info_routine_task.lua.dec` | 15 | 日常任务目录：名称、NPC id + 名字、等级下限、每周次数、奖励描述 |
| `embed/info/info_timing_task.lua.dec` | 10 | 限时任务目录，同结构 |
| `embed/info/info_task_step.lua.dec` | 17 | 功能解锁（grade + task_id → 开关哪些 UI），**并且给出跨版本等价组**：`jq_newM001 ≡ jq_xfnewM0001 ≡ jq_fs2nbM001 ≡ jq_fs1nbM001` |
| `embed/info/info_task_item.lua.dec` | 206 | 任务道具：id、名称、描述、图标 |
| `embed/mission/zj_*.lua.dec` | 8 个 NPC | 逐步骤 NPC 对话文本，编号里带步骤序（`zj_mofeng122` = 第 1 步第 22 句） |

文案侧覆盖率：1697 条里能解析出文本的 1429 条，1331 条有任务背景（93%），任务歌词多数写着「铲除谷口杂草」「击杀斩妖怪」这类目标句；文案里点名了已知 NPC 的 728/1429（51%）。

## 2. 目标 / 非目标 / 反目标

**目标**

1. 1697 条任务全部有可达的接、做、交路径，0 条落入假兜底。
2. 主线 323 个唯一节点按 4 章 17 回顺序串通，等级、经验、物品奖励与客户端表一致（灵兽经验也接上）。
3. 多任务并行：主线 + 支线 + 日常 + 活动同时存在互不干扰。
4. 任务面板、追踪栏、放弃、寻路、奖励面板、限时倒计时全部可用。
5. 日常/周常按北京时间重置，次数上限真实生效。

**非目标**

1. 不改客户端 UI 与 `rpc.cfg`（只补服务端处理）。
2. 不做组队/多人任务同步（保持现有单人语义）。
3. 不复刻原版服务端未下发的隐藏任务与赛季结算（`tpl_test` 18 条视为测试数据，不实现）。
4. 不重写已验证的序章 17 环状态机（只做面板投影与 id 对齐）。

**反目标（技术上能跑通但算失败）**

1. 玩家接了任务永远完不成，或完成不了又不能放弃。
2. 面板奖励显示 0、章节归属错。
3. 靠 GM 才能推进主线。
4. 填了 1697 条但等级曲线塌掉（一级拿 5000 经验直接满级）。
5. 老档读进来任务状态错乱或进度丢失。

## 3. 约束（硬事实）

- **C1** 客户端任务表没有条件数据，条件必须自己产出；推断必然有错，所以每步必须有「错了也能自救」的通道（GM、面板求助 886、任务使者兜底）。
- **C2** `quest_config.go` 启动期强校验，缺字段/非法即 panic（`quest_config.go:11-16`）。这条要保留：配置错误必须在启动期炸，不能带病上线。
- **C3** 存档是 msgpack 按字段名编码（`state.go` 注释），新增字段零值兼容，但**改语义**必须写迁移。
- **C4** 471 会清空客户端奖励显示，只允许对「客户端表里没有名字」的 id 发。
- **C5** 单人语义，任务进度只存在 `PlayerState`，没有跨玩家共享任务。
- **C6** 客户端版本号与等价组说明同一段剧情有多套 id；去重必须用 `info_task_step` 的等价组 + 任务名，不能只看前缀。

## 4. 方案对比

**A. 一套引擎 + 内容流水线（选定）**
扩 `QuestEngine` 成唯一任务框架（多槽、类别、周期、模式回调），写 `cmd/questgen` 从客户端数据批量生成配置，人工抽检后分批上线。前期 2–3 周投在引擎和流水线上，之后每批内容都是配置工作，1697 条同构。

**B. 按玩法族并行硬编码**（否）
照 `escort.go` / `wanshou_quest.go` 的写法一族一个状态机。短期快，但 1697 条 × 硬编码会让 `PlayerState` 字段爆炸（现在已经 6 个任务相关字段），存档兼容每加一族就要处理一次，主线与支线的状态无法统一，任务面板也没法统一渲染。这条路的债务在第 3 个月就会超过 A 的前期投入。

**C. 只保主线闭环**（否，降级为 A 的 P1 里程碑）
主线做通、其余标记「暂未开放」。见效最快，但与「实现游戏内所有任务」直接冲突。它的价值在于：A 的 P1 结束时天然达到这个状态，所以不需要单独选 C。

选 A 的关键理由：任务数据的形状是统一的（1697 条同构），硬编码与流水线的成本差异会随条目数指数放大；而 A 的前期成本主要落在「多槽 + 条件求值 + 流水线」三件事上，这三件事无论走哪条路都要做。

## 5. 设计

### 5.1 分层

```
数据层  embed/data/quests/*.json        （分片，可校验，可分批交付）
        embed/data/quest_index.json     （生成期索引：id → 分片/族/章节/等价组）
引擎层  quest_registry.go  加载 + 启动期校验 + 索引
        quest_runtime.go   状态机（接/走步/交/放弃/超时/重置）
        quest_cond.go      条件求值（step 推进 + 进度累计）
        quest_proto.go     协议编码（471/482/477/475/883…）
接入层  quest_hooks.go     现有 5 个钩子 + menu_choose + mode_finish
        npcs.go            菜单注入（giver/finisher/任务使者）
        quest_legacy.go    序章投影 + 老档迁移
工具层  cmd/questgen       lua/tasks.json → 配置草案 + 覆盖报表
```

### 5.2 QuestDef

分片格式（`embed/data/quests/main_ch1.json`）：

```json
{
  "_schema_version": 2,
  "family": "main_ch1",
  "quests": [
    {
      "id": "jq_newM001",
      "name": "[主线]隐者出世",
      "category": "【一章一回】商纣无道民生怨",
      "kind": "main",
      "level_req": 1,
      "prev": "",
      "next": "jq_newM002",
      "auto_accept": true,
      "giver":    { "scene": 1001, "npc": "接引使者", "x": 142, "y": 198 },
      "finisher": { "scene": 1001, "npc": "接引使者" },
      "steps": [
        { "kind": "talk_npc", "npc_scene": 1001, "npc_name": "接引使者", "dialog": [1,2,3], "hint": "与接引使者交谈" },
        { "kind": "fight", "enemy_id": "6001", "enemy_name": "山魈", "count": 3, "hint": "击败山魈 0/3" }
      ],
      "reward": { "exp": 5, "money": 0, "items": ["nb078"], "summon_exp": 0 },
      "limits": { "type": "once", "daily": 0, "weekly": 0, "minutes": 0 },
      "share": false,
      "story": { "start": "", "end": "" },
      "source": { "lua": "jq_new.lua.dec", "bg": "…", "lyric": ["…"] },
      "_review": { "state": "draft", "by": "", "note": "" }
    }
  ]
}
```

字段要点：

- `kind`：`main` / `side` / `routine` / `timing` / `activity` / `dungeon` / `guide`。面板分组直接用客户端 `任务类别`，`kind` 只用于服务端策略（是否可放弃、是否重置、是否进活跃度）。
- `prev/next`：主线用链；日常/支线可空，靠 `giver` 拉取。
- `auto_accept`：主线环交给下一环时自动接（沿用现有 `autoAcceptNextQuest` 语义）。
- `limits`：`once` 永久一次；`daily`/`weekly` 次数；`minutes` 限时（对应 876/878/883）。
- `_review`：`draft → checked → verified`。`verified` 才允许进主线链；`draft` 只能挂在任务使者上做灰度。

### 5.3 配置分片

| 分片 | 内容 | 规模 |
|---|---|---|
| `main_ch1..ch4.json` | 主线 323 个唯一节点，按章拆 4 个文件 | 323 |
| `prologue.json` | 序章 17 环投影（数据与 `newbie_quest.json` 同源，只读） | 17 |
| `routine.json` | 15 条日常 + 10 条限时（表驱动，见 5.9） | 25 |
| `side.json` | `zj_*` / `xuzhang` / `zm_*` / `ylc_*` | 166 |
| `dungeon.json` | `sj_*` 9 副本 + `tz_*` 挑战 | 193 |
| `activity.json` | `hd_*` 活动任务 | 192 |
| `misc.json` | `cg_*` / `zhixian_*` 等级档 / `jq_zy` 指引 | 284 |

合计 1697 减去 `tpl_test` 18 条测试数据 = 1679 条进配置。分片的意义是：单文件小、可分批 PR、启动期校验能定位到具体分片。

**主线去重规则（定死，避免 750 条合并出歧义）**：

1. 以 `jq_new` 为基准族（M 号最全、序章衔接已按它写），其余族（`jq_xf`/`jq_xfnew`/`jq_xz`/`jq_yz`/`jq_fs`/`jq_xinshou`/`jq_nb`/`jq_xfyz`/`jq_`）只用来**补 `jq_new` 里的空洞**（如 M022–M026）。
2. 合并键 = `任务类别 + 去掉[标签]的任务名`；键冲突时保留 `jq_new` 的 id，其余进该节点的 `equiv_ids[]`。
3. 链序 = 按 `任务类别` 的章回序号（一章一回 → 四章五回）排序，章回内按 M 号升序。
4. 一个键下 M 号差 > 1 且文本差异明显的（同名不同事件），拆成两个节点，`note` 记原因。
5. 结果写入 `quest_index.json`，P1 开始时把 323 这个数按实际跑出来的结果修正（允许 ±15）。

`embed/data/quest_config.json` 的处置：P1 把现有 51 条修正后并入 `main_ch1.json`，随后删除该文件与对应加载代码，registry 只读 `embed/data/quests/`。

### 5.4 步骤类型

| kind | 关键参数 | 推进事件 | 追踪渲染 |
|---|---|---|---|
| `talk_npc` | `npc_scene`/`npc_name`/`dialog[]`（可选） | `QuestOnNpcDialog` | NPC 名 + 场景 |
| `fight` | `enemy_id`/`enemy_name`/`count` | `QuestOnFightWin` | 怪物名 0/N |
| `travel` | `scene`/`x`/`y`/`radius` | `QuestOnMove` + `QuestOnSceneEnter` | 场景 + 坐标 |
| `collect` | `item_id`/`count` | `QuestOnItemGain` | 物品名 0/N |
| `use_item` | `item_id` | 背包使用回调 | 物品名 |
| `deliver` | `item_id` + `npc` | 对话时校验持有 | NPC 名 |
| `choose` | `options[]`（文本 + 后果） | `menu_choose` | 选项数 |
| `story` | `story_id` | 481/485 回执 | 无目标 |
| `escort` | `quality` | `ModeFinish(escort)` | 护送对象 |
| `mode` | `mode`/`param` | `ModeFinish(xuanguan\|shajie\|...)` | 玩法名 + 层数 |
| `wait_time` | `seconds` | 定时器 | 倒计时（883） |

现有 4 种（`talk_npc`/`fight`/`travel`/`collect`）保留，新增 7 种。`mode` 是模式族任务的统一出口，杀劫/玄关/护送/答题不再各写一套判定。

`talk_npc` 的 `dialog[]` 是可选字段：缺省时只弹 NPC 菜单（走 `npc_dialogs.json` 通用对话 + 任务的 `hint`），有值时按行号从 `const_string_table` 取句子渲染剧情对话。**不要求每步都有台词**——原版主线有大量「找人传话」环节本身就只有一句背景，硬凑台词反而失真。

### 5.5 运行时状态

```go
type QuestRuntime struct {
    ID       string
    Step     int32
    Progress map[string]int32 // key: "step3" 或 "step3__itemId"
    Done     map[int32]bool
    Accepted int64            // unix 秒
    Deadline int64            // 0 = 无限时
    Round    int32            // 日常第几轮（用于次数上限）
}

// PlayerState 新增
Quests     map[string]*QuestRuntime // 全部进行中任务
QuestLog   map[string]int64         // id → 完成时间（用于次数/周常计算）
QuestRound map[string]int32         // id → 已完成轮次（once 用 1）
```

兼容策略：`ActiveQuestID` / `QuestID` / `WanshouQuestID` / `QuestStepIndex` / `QuestProgress` / `QuestDoneFlags` 全部保留字段但**停止写入**，读档时迁移一次（见 5.11）。

### 5.6 条件求值

`quest_cond.go` 提供三个原语：

- `Advance(st, rt, stepIdx, key, delta)`：累加进度，达阈值 → `Done[stepIdx]=true`，必要时推进 `Step`。
- `Satisfied(st, def, step)`：纯函数，判断某步是否已满足（用于登录恢复、放弃后重接、GM 查验）。
- `AllStepsDone(st, def)`：交任务前置。

多步任务允许「步骤内计数」和「跨步共享计数」两种：默认每步独立；`shared_progress: true` 时同 key 共享（如「杀 10 只任意怪」拆在两步）。

### 5.7 协议矩阵

| 协议 | 现状 | 本设计 |
|---|---|---|
| 467 add_mission | 有 | 保留；`time_left` 接 `limits.minutes` |
| 468 choose_item_panel | 无 | 新增：`reward.mode="choose"` 时下发 |
| 469 del_mission | 有 | 保留；`flag` 区分完成/放弃 |
| 470 finish_mission | 有 | 保留 |
| 471 mission_info | 有（滥用） | **改造**：仅对客户端表无名字的 id 发；类别/背景取配置，不再写死 |
| 472 login_finish | 有 | 保留 |
| 473/474 accept/finish panel | 有 | 保留 |
| 475 show_lyric | 无 | 新增：任务开始/完成播歌词（配置 `lyric`） |
| 476/477/478 reward panel | 无 | 新增：交任务后按 `reward.mode` 下发 |
| 483 cancel_mission | 无 | 新增：放弃 → 清 `Quests[id]`，可放弃类任务回退到 giver |
| 484 choose_item_finish | 无 | 新增：奖励选择回执 |
| 487 trans_to_mission_npc | 无 | 新增：面板点目标 → 服务端回 37 路径（复用 `sendPath`） |
| 876/878/883 限时 | 无 | 新增：`limits.minutes` 任务下发倒计时 |
| 885/886 面板求助 | 无 | 新增：返回当前步 hint（推断错了玩家能看到下一步去哪） |

### 5.8 NPC 挂载

三级来源，优先级从高到低：

1. **文案点名**：任务背景/歌词里出现的 NPC 名 → `npcs.json` 同名同场景 → 绑定。当前覆盖 51%。
2. **剧本对齐**：`zj_<npc>.lua.dec` 里步骤编号对应的任务，按步骤序绑定（覆盖 8 个 NPC 的支线）。
3. **任务使者兜底**：每个场景放一个「任务使者」虚拟 NPC（不进 `npcs.json`，走 `pushSceneNPCs` 注入，形象复用现有 NPC 的 shape/icon，见 §9），按 `level_req` 列出该场景 `draft` 状态任务。**这一层保证 100% 可达**，`verified` 任务逐步从使者迁回原版 NPC。

使者 NPC 的对话框直接复用 `BuildShowQuestPanelContent`，选项为「接受/放弃/继续」，不需要新面板。

### 5.9 奖励、等级、功能解锁

- 奖励：经验/金钱/物品/灵兽经验**一律取客户端表**（`tasks.json` 与 lua 一致），不写死。`questgen` 生成时把客户端值填进去，校验器比对 lua 与 tasks.json 差异，不一致取 lua。
- 等级：客户端没给 `level_req`，用「章节目标等级表」反推：每章开头定一个目标等级（一章 1–20、二章 20–35、三章 35–50、四章 50–65），章内按累计经验插值到 `ExpNextForLevel`。表放 `embed/data/quest_level_curve.json`，实现者可调，但**必须过回放断言**（每环等级落在目标区间）。
- 功能解锁：`info_task_step` 17 条（grade + task_id → UI 开关）做成表，任务完成时校验并记录，别看死在某条主线 id 上（等价组取并集）。
- 日常/限时：`info_routine_task` 15 条、`info_timing_task` 10 条直接映射成 `routine.json` 的 25 条配置，`npcid` 就是 giver，`count`/`weekly_count` 进 `limits`，奖励描述进 471 文案。这 25 条不需要逐条推断条件——它们的条件是「玩法完成」，走 `mode` 步。

### 5.10 周期 / 次数 / 放弃 / 重接

- `once`：`QuestRound=1` 后不再出现。
- `daily`：`QuestLog[id]` 是今天则隐藏；跨天（北京时间）清 `QuestRound`。
- `weekly`：同上，按 ISO 周。
- 放弃：`kind=main` 不可放弃（对齐客户端 `btn_giveup` 对「主线」禁用的逻辑）；其余可放弃，进度清空，任务回到 giver。
- 重接：放弃过的任务可重接，`Progress` 从 0 开始；`QuestLog` 完成记录不删。

### 5.11 老档迁移

读档时若 `Quests == nil`：

1. `ActiveQuestID != ""` → `Quests[ActiveQuestID] = {Step: QuestStepIndex, Progress: QuestProgress, Done: QuestDoneFlags}`。
2. `QuestID != ""` 且不在 `Quests` → 建一条 `Step:0` 的空运行时（这类多半是 S2 的假任务，迁移日志记一条 warn，玩家可放弃）。
3. `WanshouQuestID` / `ShajieItemQuest` 保持原逻辑，不并进来（它们有独立状态机，P3 再收编）。
4. 迁移只做一次，`QuestMigrated=true` 标记。

### 5.12 序章衔接

序章 17 环状态机不动（已验证、有专属动画与引导）。做两件事：

1. `prologue.json` 把 17 环投影成 QuestDef（`runtime:"newbie"`，只读），让任务面板/追踪/日志对序章和主线用同一套渲染。
2. 序章结束（`NewbieStage=18`）不再直接跳 `jq_newM015`，改为按主线链从 `jq_newM001` 起播——但要先确认 `jq_newM001–M014` 的剧情是否与序章 17 环重复。若重复（大概率），则主线链从 `jq_newM015` 起，同时把这 14 环标记 `hidden_by_prologue`，避免玩家看到两套同剧情任务；功能解锁按等价组并集补触发（修 S6 的 UI 解锁丢失）。

这条留了个判断题给实现者（见 §9）。

### 5.13 内容流水线 `cmd/questgen`

输入：`embed/mission/*.lua.dec`、`fs2_emu_dev/data/tasks.json`、`embed/data/npcs.json`、`embed/info/info_task_{step,item}.lua.dec`、`embed/info/info_{routine,timing}_task.lua.dec`。

步骤：

1. 解析 `const_task_table` → `{id, 名, 类别, 经验, 金钱, 物品, 背景, 歌词}`，与 `tasks.json` 交叉校验。
2. 用 `info_task_step` 等价组 + 类别内任务名去重，产出主线唯一序列（323 个节点）与每节点 `equiv_ids[]`。
3. 目标推断：歌词/背景关键词 → 步骤类型（`杀|击杀|击败|消灭`→fight；`采集|收集|购买|获得|拾取`→collect；`与…对话|交谈|询问|找…`→talk_npc；`前往|进入|回到|抵达`→travel）。数值（N 只/个）用正则抽。
4. NPC 解析：文案人名 → `npcs.json`（同名同场景优先，唯一同名直接取）；失败留空，标 `draft`。
5. 输出 `quests/*.json`（`_review.state=draft`）+ `quest_coverage.csv`（id、族、章节、推断置信度、缺口字段）。

规则：**置信度 < 阈值的节点不进主线链**，只挂任务使者；人工 `verified` 后由校验器合入链。

覆盖率目标：自动生成能填满 100% 的元数据、≥70% 的步骤类型、≥50% 的 NPC；剩余靠人工抽检补。

### 5.14 GM、观测、回放

- `gmtask.go` 扩：`quest list/accept/finish/reset/skip`（skip 只跳当前步，用于卡死自救）。
- 每个任务状态变化打一条结构化日志（id、from→to、step、耗时），便于回归时定位。
- 回放：用 `cmd/fsreplay` 写主线脚本，逐环断言「当前任务 id、等级区间、奖励到账」。这是 P1 的验收手段，不是可选工具。

## 6. 分批

### P0 修硬伤（1 周，必须先做）

1. 多槽 `Quests` + 迁移。
2. 471 改造（仅无名字 id 发；类别来自配置）。
3. 删假兜底：未实现任务不注入菜单项，不再假装可接。
4. 补 483 放弃、487 寻路、477 奖励面板、475 歌词。
5. 奖励改取客户端表（先只对已实现的 110 条生效）。

验收：面板奖励不再显示 0；任意任务可放弃；点追踪目标能寻路；不存在「接了完不成也交不掉」的任务。

### P1 主线全通（3 周）

- 顺序：`jq_newM001–M070`（替换现有 51 条占位）→ 一章二回/三回 → 二章 → 三章 → 四章。
- 每章三步：`questgen` 生成草案 → 人工抽检（NPC、条件、等级）→ 回放断言。
- 交付 323 个唯一节点，`_review=verified`。

验收：新档 1 级跑到四章末，回放脚本零人工干预通过；每环等级落在章节区间；主线环经验总和与客户端表一致。

### P2 日常循环（2 周）

- 25 条表驱动日常/限时（`info_routine_task` + `info_timing_task`）。
- 斩妖 90 条等级档（`zhixian_*`）、`cg_*` 149 条里的玩法类、师门/家族（`cg_smll` 26）。
- 次数、周次数、跨天/跨周重置、897/882 计数全部接真实玩法。

验收：连续 3 天模拟跨天，次数正确重置；每类每日上限生效；活动面板次数与实际完成一致。

**执行记录（2026-12-13）**：已落地日常次数引擎（`quest_daily.go` + `PlayerState.DailyDone/WeeklyDone`）、
日常 68 条（日行一善 / 赏金 / 日常护送外的常规 / 师门 / 农场 / 家族 / 传闻）、新手引导 43 条、
活动 89 条（周末 17 + 轮换 72）。与计划的差异：`info_routine_task` 的 25 条日常没有 task id 也没有
结构化目标，其完成路径依赖尚未实现的玩法系统（农场/游乐场/猜成语/地宫），本批先不做，
改由「客户端表里可跑的任务」顶上；斩妖 90 条等级档实为 `zhixian_*` 支线（已按支线收编）。
活动窗口是本项目自定口径（周末 + 周轮换），不是客户端数据，详见 `docs/questgen.md`。

### P3 支线与其余（4 周）

- `zj_*` 76、`xuzhang` 32、`zm_*` 43、`ylc_*` 15 → `side.json`
- `hd_*` 192 → `activity.json`
- `sj_*` 172（余 7 副本）、`tz_*` 21 → `dungeon.json`
- `jq_zy` 45 指引任务 → 并入序章投影或 `misc.json`

验收：1679 条全部有接交路径；覆盖报表 1697/1697（18 条 `tpl_test` 标注「测试数据，不实现」）；0 条落假兜底。

#### 执行记录（2026-12-13）

P3 实际口径与当初估的不一样，按数据修正如下（明细见 `docs/quest-coverage.md`）：

- 1697 条 id 里 **685 条是同名变体**（同一段剧情的职业/版本分支，如 `jq_xfnew` 85 条、
  `jq_xz1` 30 条都与主线同名）。这些不重复投放，只在 `equiv` 里做 id 折叠，
  否则同一段剧情会在同一个 NPC 上挂出五六条一模一样的任务。
- 已落地：主线 324、支线 182（含传记 76 + 挑战 14）、日常 86、引导 43、活动 91、
  杀劫副本内 110、护送 4。
- 剩余 **169 条独有任务**全部卡在别的玩法本身，不是任务系统能补的：
  活动后续步骤 47（已按族折叠成可重复活动）、升级推荐面板 23、小游戏 21（游乐场/算卜）、
  封神榜 18、测试占位 16、阵法/灵兽/装备打造/元气 11、地宫与十绝阵 7、护送 4、
  杀劫未引用变体 3、零散 19（结拜 2、争妍园 3、家园 1 等，对应系统未实现）。
- 因此「所有任务」在本项目里的可交付口径改为：**去重后的独有内容全部有接交路径，
  玩法依赖项等对应玩法落地后按同一流水线补**（`questgen` 一行命令重跑即可）。

## 7. 验收标准

1. `questgen --check` 全量零 error、零 `draft` 进主线链。
2. 单测：每种 step 至少 2 例（成功/重复计数不越界）；迁移测试（老档 → 新结构字段一致）；471 只在白名单 id 上出现；两条任务并行互不影响。
3. 回放：主线 323 环脚本通过，断言等级与奖励。
4. 数据一致性：配置奖励 == 客户端表奖励（脚本比对，允许 `tpl_test` 例外）。
5. 反目标自检：随机抽 30 条任务，人工从建号走到交付，不需要 GM。

## 8. 风险与对策

| 风险 | 影响 | 对策 |
|---|---|---|
| 条件推断错（把「对话」判成「击杀」） | 玩家卡住 | 每步有 `hint` 可通过 886 显示；GM skip；`draft` 任务只挂使者不进链 |
| NPC 绑定错（同名不同人） | 找不到人 | 同名同场景优先；追踪里写场景名；使者兜底 |
| 等级曲线与本服经验公式冲突 | 升级过快/过慢 | `quest_level_curve.json` 可调 + 回放断言区间 |
| 1697 条内容量 | 工期失控 | 流水线 + 分片 + 每批可交付；P1 完成即达到「可玩主线」 |
| 老档迁移出错 | 玩家进度丢失 | 迁移前 dump 快照（`cmd/dumpstate`），迁移幂等，保留旧字段只读 |
| 客户端 471 行为理解偏差 | 面板显示异常 | P0 用真机验证三种情形（有名字/无名字/自造 id）再定白名单 |

## 9. 留给实现者的决定

1. `prologue.json` 的 `runtime:"newbie"` 投影是否值得做，还是序章干脆不进面板（序章只有 17 环，玩家很快就过）。
2. `jq_newM001–M014` 与序章 17 环重复到什么程度、要不要 `hidden_by_prologue`（§5.12 的判断题）。
3. 任务使者 NPC 的摆放坐标与形象来源（每场景一个，选主城传送点附近；形象 id 从 `npcs.json` 里挑一个通用人形条目复用，不新增资源）。
4. `dialog[]` 行号引用规则：`const_string_table` 的 key → 行号，是否按 `zj_<npc><step><seq>` 编号解析。
5. 杀劫/玄关/护送是否 P2 就收编到 `mode` 步，还是等 P3（我倾向 P2 收编护送，杀劫/玄关留 P3）。
6. 主线不可放弃的判定用 `kind` 还是用客户端 `任务名` 里的「主线」前缀（客户端 `task_panel` 是按名字 `find("主线")` 判断的，服务端最好跟它一致）。
