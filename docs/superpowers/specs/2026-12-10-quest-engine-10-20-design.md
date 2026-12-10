# 通用 QuestEngine 设计文档 —— 打通角色 10-20 级主线任务链

日期：2026-12-10
状态：已审批通过（4 Section 用户逐段确认）

---

## 1. 背景与目标

### 1.1 现状
- 项目已有三套**独立硬编码**的小任务（无通用引擎）：
  - 斩妖（zhixian_zyM001）：`PlayerState.QuestID` + `ZhanmoKills` + `ZhanmoNeed`，硬编码于 `quest.go`
  - 护送（`cg_hslvM001` 等）：`PlayerState.EscortTaskID` + `EscortKind` + `EscortEndScene`，硬编码于 `escort.go`
  - 万兽鼎（41 级）：`PlayerState.WanshouStage`，硬编码于 `wanshou_quest.go`
- **杀劫副本有完整的任务链引擎**（`ShajieFlow`：`ShajieFlowNode` + 条件类型 + 实体交互 + 链式推进），但强绑定副本生命周期、Stage 场景拷贝、StageEntity 实体系统，无法直接用于常规主线
- 客户端 Lua 提供了**展示层元数据**（任务名/背景/经验/金钱/物品），但**缺失服务端推进逻辑所需字段**（接交 NPC、判定条件、前置/下一个任务、场景流转）——需自行补齐

### 1.2 目标
抽一套**通用 QuestEngine**（参考 ShajieFlow 核心设计但解耦副本绑定），实现：
1. 数据驱动的任务链配置（JSON schema）
2. PlayerState 通用状态字段
3. 事件驱动的完成判定 + 链式自动推进
4. NPC 菜单自动查询（不再硬编码「辛甲 → 斩妖」这类特判）
5. 打通 `jq_newM` 主线 10-20 级全部节点

---

## 2. QuestConfig 配置 Schema

### 2.1 文件位置
`embed/data/quest_config.json`

### 2.2 结构
```json
{
  "_schema_version": 1,
  "quests": {
    "<task_id>": {
      "id":        "jq_newM001",
      "name":      "[主线]隐者出世",
      "level_req": 0,
      "jingjie_req": 0,
      "prev":      null,
      "next":      "jq_newM002",
      "accept":    { "npc_scene": 2201, "npc_name": "元始天尊", "dialog": "..." },
      "finish":    { "npc_scene": 2201, "npc_name": "杨戬",     "dialog": "..." },
      "condition": { "type": "talk_to_npc", "target": {"scene":2201,"name":"杨戬"} },
      "reward":    { "exp": 5, "money": 0, "items": ["nb078"] },
      "effects":   [{"type":"scene_transport","scene":1001,"x":200,"y":200}]
    }
  }
}
```

### 2.3 condition.type（5 种）

| type | 字段 | 说明 | 触发钩子 |
|---|---|---|---|
| `talk_to_npc` | `{scene, name}` | 与指定 NPC 对话即完成 | `OnNpcDialog` |
| `kill_n_monsters` | `{res_id, count}` | 杀 N 只指定怪物 | `OnFightWin` |
| `collect_items` | `{item_id, count}` | 背包累计持有 N 个指定物品 | `OnItemGain` |
| `reach_scene` | `{scene}` | 到达指定场景 | `OnSceneEnter` |
| `reach_coord` | `{scene, x, y, radius}` | 到达场景坐标（切比雪夫） | `OnMove` |

### 2.4 effects（完成后触发，可多条）

| type | 字段 | 说明 |
|---|---|---|
| `scene_transport` | `{scene, x, y}` | 传送玩家 |
| `spawn_monster`   | `{res_id, count, radius}` | 在玩家附近刷怪（接任务时触发，非完成时） |
| `grant_item`      | `{item_id, count}` | 发物品（与 reward.items 同发放通路） |
| `trigger_story`   | `{story_id}` | 触发客户端剧情脚本（预留，暂不实现） |

### 2.5 启动期校验（Go 侧硬约束，缺失/非法启动报错）
1. 每个 quest 的 id 必须在 `tasks.json`（客户端导出，1697 条）里能找到
2. 链式闭环：`prev` 指向存在的 quest 或为 null（链头）；`next` 指向存在的 quest 或为 null（链尾）
3. `condition.type` 必须是 5 种之一，字段与类型匹配
4. `accept` / `finish` 的 `npc_scene + npc_name` 必须在 `npcs.json`（info_world_npc 导出的 276 NPC）里能找到

---

## 3. PlayerState 字段 + NPC 菜单联动

### 3.1 PlayerState 新增字段（与现有 QuestID / ZhanmoKills / EscortTaskID / WanshouStage 并存，**不互斥**——主线任务自动链式推进，斩妖/护送/万兽鼎是独立日常）

```go
// ===== 通用任务引擎（QuestEngine） =====
ActiveQuestID   string            // 当前进行中的任务 id（一次只做一个）
QuestProgress   map[string]int32  // 计数类条件进度 {quest_id: 已完成数量}
QuestDoneFlags  map[string]bool   // 单次触发类条件标记 {quest_id: 是否已触发}
CompletedQuests map[string]bool   // 已完成任务（幂等去重 + 链门禁）
```

### 3.2 NPC 菜单自动查询（替代现有硬编码「辛甲 → 斩妖」）

```go
// NPCMenuForPlayer 改动：对每个 NPC，查它的 (scene, name) 是否匹配 quest_config 里的
// accept 或 finish NPC；匹配就自动生成接/交任务菜单项。
// 保留现有硬编码（斩妖/护送/万兽鼎）作为额外日常任务入口。
func NPCMenuForPlayer(st *PlayerState, npcs []NpcEntry, npcInfo NpcEntry) []NPCMenu {
    menus := []NPCMenu{}

    // 交任务：当前任务完成 & NPC 匹配 finish
    if q, ok := CurrentQuest(st); ok && IsQuestComplete(st, q) {
        if MatchNPC(q.Finish, st.SceneID, npcInfo.Name) {
            menus = append(menus, NPCMenu{
                ActionKind: "quest_finish",
                Text:       q.Name + "（提交）",
                Payload:    q.ID,
            })
        }
    }

    // 接任务：prev 已完成 & level_req 满足 & NPC 匹配 accept
    for _, q := range UnlockedQuests(st) {
        if MatchNPC(q.Accept, st.SceneID, npcInfo.Name) {
            menus = append(menus, NPCMenu{
                ActionKind: "quest_accept",
                Text:       q.Name,
                Payload:    q.ID,
            })
        }
    }

    // 保留现有硬编码（斩妖/护送/万兽鼎）
    // ... 不动 ...
    return menus
}
```

### 3.3 关键辅助函数（`quest_engine.go`）
- `CurrentQuest(st)` → ActiveQuestID 对应的 QuestConfig（或 nil）
- `IsQuestComplete(st, q)` → 按 condition.type 判定
- `UnlockedQuests(st)` → prev ∈ CompletedQuests + level_req ≤ st.Level 的 quest 列表
- `MatchNPC(acceptOrFinish, scene, name)` → (scene, name) 是否匹配配置

### 3.4 与现有硬编码任务的兼容
斩妖/护送/万兽鼎**保留不动**。它们作为独立日常任务存在于 NPC 菜单，与 QuestEngine 的主线任务条目并存。后续可以逐步迁移到 QuestEngine（配置 JSON 里加 `category="side"` 标记），但第一轮不动。

---

## 4. 引擎核心逻辑

### 4.1 接任务（HandleQuestAccept）

客户端点 NPC 菜单 → 488 协议 → 服务端验证 → 设置 ActiveQuestID → 推客户端

```
1. 参数校验：quest_id ∈ quest_config.quests
2. 解锁门禁：prev ∈ CompletedQuests + level_req ≤ st.Level
3. 状态校验：ActiveQuestID 为空 + quest_id ∉ CompletedQuests
4. 写状态：ActiveQuestID = quest.ID；QuestProgress[quest.ID] = 0；QuestDoneFlags[quest.ID] = false
5. 推客户端：469 add_mission(quest.ID, 0)；473 track_desc(quest.ID, targets)
6. effects（spawn_monster 在接任务时触发——自动在 accept NPC 附近刷怪）
7. 落盘
```

### 4.2 交任务（HandleQuestFinish）

客户端点 NPC 菜单 → 489 协议 → 验证完成 → 发奖励 → 链式推进

```
1. 参数校验：quest_id ∈ quest_config；quest_id == ActiveQuestID
2. 完成判定：IsQuestComplete(st, quest) → 未完成拒绝
3. 发奖励：GrantExp + Gold + Items（整批原子性，失败回滚）
4. effects（scene_transport / grant_item / trigger_story）
5. 链式推进：CompletedQuests[quest.ID] = true；ActiveQuestID = ""；清理 QuestProgress/DoneFlags；
   quest.Next 非空 → ActiveQuestID = quest.Next；QuestProgress[quest.Next] = 0
6. 推客户端：468 del_mission(quest.ID)；469 add_mission(quest.Next, 0)；473 track_desc(quest.Next)
7. 系统提示（下次体验优化）："完成【X】，【Y】已激活"
8. 落盘
```

### 4.3 事件钩子（5 种条件的触发入口）

| condition.type | 钩子函数 | 挂载位置 | 推进方式 |
|---|---|---|---|
| `talk_to_npc`   | `OnNpcDialog(st, scene, name)`   | npcs.go HandleNpcDialog 末尾 | 匹配 → 置 QuestDoneFlags[ActiveQuestID]=true → 自动在 NPC 菜单显示「提交」 |
| `kill_n_monsters` | `OnFightWin(st, res_id)`        | fightflow.go 战后收尾 | 匹配 → QuestProgress++ → 达到 count 置 DoneFlag |
| `collect_items`   | `OnItemGain(st, item_id, count)` | bag_state.go GrantItem | 匹配 → QuestProgress+=count → 达到 count 置 DoneFlag |
| `reach_scene`     | `OnSceneEnter(st, scene_id)`     | scene.go 场景进入 | 匹配 → 置 DoneFlag |
| `reach_coord`     | `OnMove(st, scene, x, y)`        | quest.go HandleMove 末尾 | 切比雪夫距离 ≤ radius → 置 DoneFlag |

**完成后自动体验优化：** DoneFlag 置 true → IsQuestComplete 返回 true → NPC 菜单自动出现「提交」按钮 → 玩家走到 finish NPC 点一次对话即可（不需要额外操作）

### 4.4 IsQuestComplete 判定

```go
func IsQuestComplete(st *PlayerState, q QuestConfig) bool {
    switch q.Condition.Type {
    case "talk_to_npc", "reach_scene", "reach_coord":
        return st.QuestDoneFlags[q.ID]
    case "kill_n_monsters", "collect_items":
        return st.QuestProgress[q.ID] >= q.Condition.Count
    }
    return false
}
```

### 4.5 回退兜底
- 完成条件未满足 → HandleFinish 拒绝，返回 463 rpc_client_err(need=xx)
- ActiveQuestID 对应 quest 配置被删除（热更新）→ 查不到时自动清空 ActiveQuestID 并记录日志
- CompletedQuests 已包含某任务 → 接任务门禁拦截
- 战斗胜利时 PlayerState 已在 actor 锁内 → OnFightWin 直接改，无竞态

---

## 5. 10-20 级主线节点补齐

### 5.1 剧情线选择
`jq_newM` 系列（镇国府/西昆仑），共约 22 个节点。客户端 `info_newbie_guide` 的 UI 解锁门控对应关系：

| 客户端解锁等级 | 对应主线阶段 |
|---|---|
| —（初始） | M001~M012：灵山→黄巾力士→开启装备→收服灵兽（0-9 级引导） |
| 9（飞行） | M012~M015：开兽笼 → 除暴安良（约 10 级） |
| 10（杀劫/算卜） | M015~M017：姜子牙指点→初入轩辕坟（约 12 级） |
| 11（祈福/安全锁） | M017~M028：轩辕坟妖乱（约 15 级） |
| 15（摆摊） | M028~M062：降服小妖→为民除害（约 20 级） |

### 5.2 补齐策略
每个节点缺失的服务端字段从以下权威源反推：

| 字段 | 权威源 | 兜底 |
|---|---|---|
| accept.npc_scene | info_world_npc 按 NPC 名字反查 Scene | story_nb1_X 场景 id |
| accept.npc_name | tasks.json background 里提的 NPC 名字 | story_nb1_X 角色 |
| finish.npc_scene | 与 accept 相同（主线接交通常同一 NPC） | 同上 |
| finish.npc_name | 大部分与 accept 相同 | 同上 |
| condition.type | background 关键词推断（战胜→kill / 交谈→talk / 前往→reach_scene） | talk_to_npc 兜底 |
| condition.target | 按 type 反查 res_id / scene_id | 启动期校验拦下，需人工补 |
| effects | 跨场景任务自动加 scene_transport | 空数组 |

### 5.3 引擎实现顺序

```
Step 1: quest_config.go     — JSON 加载 + 启动期校验 + QuestConfig 结构
Step 2: quest_engine.go     — PlayerState 字段迁移 + IsQuestComplete + CurrentQuest + UnlockedQuests + MatchNPC
Step 3: quest_handler.go    — HandleQuestAccept / HandleQuestFinish（改现有 HandleAcceptMission / HandleFinishMission 分发）
Step 4: quest_hooks.go      — 事件钩子（OnFightWin / OnNpcDialog / OnItemGain / OnSceneEnter / OnMove）
Step 5: 改 npcs.go          — NPCMenuForPlayer 通用查询 + 保留现有硬编码
Step 6: 填 quest_config.json — 10-20 级全部节点（补齐后一次性审批）
Step 7: 写测试              — 全链路模拟（接→判定→交→链式推进）
```

### 5.4 风险与边界

| 风险 | 处理 |
|---|---|
| 部分怪物 res_id 在 info_enemy_picture 里找不到 | 启动期校验拦下 quest_config.json；手动查 info_fight_scene 或 info_character_name |
| 场景 2201（灵山）/ 1001（新手村）/ 1002（西岐）服务端数据不全 | 搜 map_new/ 目录确认；缺失时补最小场景数据（NPC + 传送门） |
| 新角色默认 60 级但主线 level_req=0 → 自动解锁到链顶 | 使用 `jq_newM` 的 `grade` 字段（客户端任务实际等级门控）作为 level_req，低等级节点手动接 |
| reach_coord 坐标容差与客户端判定口径不一致 | 复用现有 `quest.go ApplyMovePath` 的切比雪夫距离，统一口径 |
| 任务链式中间节点条件配置错导致卡死 | 服务端日志 + 客户端任务追踪面板显示当前状态，便于排查 |

---

## 6. 参考设计

- **杀劫 ShajieFlow**（`shajie_flow_data.go` + `handlers/shajie_flow.go`）：条件类型枚举、链式结构、实体交互分派同源设计，但副本专属特性（StageEntity / item_use.Hazards / 乔装 / 传送门 / SpeedCheck）**不复用**
- **现有硬编码任务**（quest.go 斩妖 / escort.go 护送 / wanshou_quest.go 万兽鼎）：作为独立日常任务保留，QuestEngine 不与其互斥

---

## 7. 未来扩展（不在本轮范围）

- 师门任务（`cg_smllM004*` 收集物资）
- 常规斩妖（`cg_zyM001`）
- 护送（`cg_hslvM*`）
- 每日推荐（`cg_fs2tj1M*`）
- 以上均可逐步迁移到 QuestEngine，配置加 `category="side"` 标记 + 周期性重置（每日/每周跨天清空已接状态）
