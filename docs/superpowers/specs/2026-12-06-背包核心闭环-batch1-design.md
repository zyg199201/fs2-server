# 背包核心闭环（第一批）设计

- 日期：2026-12-06
- 状态：已实施（2026-12-06）
- 范围：背包/物品子系统第一批；组队见后续批次
- 权威依据：客户端 `rpc.cfg`、`panel/item/item_frame.lua`、`panel2/item/item_frame.lua`、`data/info/*.lua`、服务端现有物品发放链路

## 1. 背景

客户端背包协议 376~384 中，服务端目前只注册了 383（物品使用）。其余协议未注册，且服务端没有栏位模型、容量上限、叠加上限、出售、拆分、丢弃实现。结果是客户端能打开背包、看到 365 下发的物品，但拖拽、整理、拆分、丢弃、出售等操作全部无效。

第一批目标：把背包从“只有总数”升级为“服务端权威的栏位模型”，打通移动、拆分、丢弃、查询、锁定、出售、容量校验和登录回放。

## 2. 范围

### 2.1 本批实现

| 协议 | 功能 |
|---|---|
| 374 `rpc_client_itembag_size` | 下发背包格数 |
| 376 `rpc_server_item_bagmove` | 物品移动到另一页 |
| 377 `rpc_server_item_del` | 丢弃 / 宝石拆解 |
| 378 `rpc_server_item_info` | 查询物品详情 |
| 379 `rpc_server_item_move` | 精确栏位移动/换位 |
| 381 `rpc_server_item_split` | 拆分叠加物品 |
| 382 `rpc_server_item_tips_req` | 请求物品提示 |
| 384 `rpc_server_set_itemlock` | 锁定/解锁（协议兼容） |
| 858 `rpc_server_product_sell` | NPC 商店出售 |

同时实现：整理排序（客户端连续 376/379）、容量校验、登录回放、叠加上限、锁定限制。

### 2.2 本批不实现

- 380 `rpc_server_item_send`（赠送好友）：依赖好友/邮件系统，放到第三批。
- 物品过期、绑定：客户端没有权威字段，本批不做。
- 玩家主动扩容道具：客户端没有对应物品/协议；本批只提供 `ExpandBag(st, pages)` 服务端函数，供 GM 指令或活动脚本调用。
- 组队、自动匹配、排行队伍：第二批/第三批。

## 3. 现状与关键事实

- 客户端背包按 **每页 36 格**、最多 **4 页**（`panel/item/item_panel.lua:46-59` 的 `FRAME_NORMAL_1..4`）。
- 374 由服务端下发，客户端只接收；当前服务端从未发送。
- 376 客户端调用为 `rpc_server_item_bagmove(ctx, itemId, fromBag, toBag)`，`fromBag/toBag` 是页号（`panel/item/item_frame.lua:138`）。
- 379 使用 `item_move_t{iItemId, pos_from{iBag,iPos}, pos_to{iBag,iPos}}`（`rpc.cfg:266-269`）。
- 381 客户端调用为 `rpc_server_item_split(ctx, itemId, count)`，要求 `1 <= count < 当前数量`（`item_frame.lua:788-794`）。
- 377 丢弃会删除**整堆/整个实例**；对宝石则先按等级拆解为结晶符文（`item_frame.lua:373-401`）。
  - 宝石拆解数量：`ui.BAOSHI_EXCHANGE_ITEM_SET = {1,2,6,18,54,162,324}`，按宝石 `level` 取；结晶符文 cType 为 `ZH00118`。
- 384 客户端当前没有调用点；仅 `rpc.cfg:2097` 有定义，本批按协议实现但标记“客户端暂无入口”。
- 858 客户端调用为 `rpc_server_product_sell(ctx, itemId, count, npcId, sectionId)`（`panel2/item/item_frame.lua:983`）。
- 出售价格表：客户端 `info_item_price`；`price_type=0` 为铜钱，`1` 为功勋，`2` 客户端不显示价格（按不可出售处理）。
- 叠加上限：物品配置的 `iMaxAmount`（如 `info_normal_item.lua:9` 的 9999）。
- 服务端现状：`PlayerState.Items[cType]=总数`、`ItemInst[cType]=实例id`、`GemItems[instID]=cType`、`EquipInstances[].Bag/Pos`；没有统一栏位索引（`state.go:37-51`）。

## 4. 数据模型

### 4.1 新增字段

```go
// BagStack 普通可叠加物品的一堆；每种 cType 允许存在多堆（拆分产生）。
type BagStack struct {
    InstID uint32 // 客户端 iItemId，全局唯一
    CType  string
    Amount uint32
    Slot   int32 // 1..BagSize
}

// BagRef 统一栏位引用，覆盖普通物品、宝石、装备实例。
type BagRef struct {
    Kind   uint8  // 0=普通堆叠 1=宝石 2=新版装备
    CType  string
    InstID uint32
}
```

`PlayerState` 新增：

- `BagSize int32`：当前格数，持久化。
- `BagStacks []BagStack`：普通堆叠物品的权威栏位数据。
- `ItemLocks map[uint32]int32`：实例 id → 锁定类型，持久化，覆盖普通物品/宝石/装备。
- `SlotIndex map[int32]BagRef`：栏位 → 引用，登录时重建，不持久化（`msgpack:"-"`）。
- `GemSlots map[uint32]int32`：宝石实例 → 栏位。
- 保留 `Items[cType]` 作为“总数派生值”，由 `recomputeItemTotals()` 维护，兼容现有只读消费方。
- 保留 `ItemInst[cType]` 作为兼容字段，指向该 cType 的第一堆；新逻辑不再用它做栏位判断。
- 保留 `ItemPosSeq` 兼容旧档；迁移后置为当前最大 Slot，不再作为分配依据。

### 4.2 迁移

`normalizeState` 增加 `normalizeBag`：

1. 若 `BagStacks` 为空且 `Items` 非空：按 cType 字典序排序，为每个 cType 建一堆，实例 id 取 `ItemInst[cType]`（缺失则分配），按顺序分配 Slot。
2. 宝石：按 `InstID` 升序排序，每个实例建 `BagRef`，分配 Slot。
3. 装备：按 `InstID` 升序排序，沿用 `EquipInstances[].Bag/Pos`；`Bag/Pos` 非法时重新分配。
4. `BagSize = max(36, ceil(占用格数/36)*36)`，上限 144；超过 144 时**拒绝该角色登录**并记录 GM 处理清单，不删除、不移动任何物品。
5. 重建 `SlotIndex` 和 `GemSlots`，`recomputeItemTotals()`。

### 4.3 栏位分配

- `allocateSlot(st, page int32) (int32, bool)`：在指定页找最小空位；`page=0` 表示全背包。
- `freeSlot(st, slot)`、`moveSlot(st, from, to)`、`swapSlot(st, a, b)`。
- 所有栏位操作必须同时更新 `SlotIndex`、对应存储（`BagStacks`/`GemSlots`/`EquipInstances`）和派生总数。
- 发放入口统一先 `HasFreeSlots(st, n)`，再分配；失败不产生任何半发放。

## 5. 规则配置

新增 `embed/data/bag_rules.json`，启动时校验，非法直接启动失败：

```json
{
  "pageSize": 36,
  "initialPages": 1,
  "maxPages": 4,
  "defaultStackMax": 999,
  "sell": {
    "priceTable": "info_item_price",
    "requireKnownSection": true,
    "priceTypeCurrency": { "0": "money", "1": "merit", "2": "unsellable" }
  },
  "lock": {
    "blockDrop": true,
    "blockSell": true,
    "blockSplit": true,
    "blockTrade": true
  },
  "gemDecompose": {
    "resultCType": "ZH00118",
    "countByLevel": [1, 2, 6, 18, 54, 162, 324]
  }
}
```

新增 `embed/data/item_meta.json`（由脚本从客户端 `info_*_item.lua.dec` 生成），至少包含：

- `cType`、`name`、`iMaxAmount`、`cannotdrop`、`is_important`、`grow`、`itemType`（普通/宝石/装备/任务）。

服务端启动时加载并校验：`iMaxAmount >= 1`，未知 cType 默认 `defaultStackMax`，`cannotdrop=1` 的物品拒绝丢弃/出售。

## 6. 协议设计

### 6.1 374 背包格数

- 时机：登录回放开始时、`ExpandBag` 后。
- 参数：`iBag=1, iSize=BagSize`。
- 客户端只会重置当前背包的页数；不需要额外刷新 365。

### 6.2 376 移动物品到指定页

- 参数：`itemId, fromBag, toBag`。
- 校验：物品存在、属于该玩家、未锁定、`fromBag` 与当前所在页一致、`toBag` 在 `1..ceil(BagSize/36)`。
- 行为：在目标页找最小空位；移动成功回 `369 item_move`（`pos_from={1,旧Slot}`，`pos_to={1,新Slot}`）。
- 目标页满：不回包，记录日志；客户端保持原位置。

### 6.3 379 精确栏位移动/换位

- 参数：`item_move_t{iItemId, pos_from{iBag,iPos}, pos_to{iBag,iPos}}`。
- 校验：物品存在、`pos_from` 与当前栏位一致、两端都在 `1..BagSize`、源物品未锁定；目标有物品时目标也不能锁定。
- 行为：
  - 目标空：移动；
  - 目标有物品：交换两件物品的栏位；
  - 失败不回包。
- 成功后回 `369` 给本人。
- 支持客户端整理排序时的连续 379；每次独立校验，不做批量事务。

### 6.4 377 丢弃 / 宝石拆解

- 参数：`itemId`。
- 通用校验：存在、属于本人、未锁定、`cannotdrop=0`。
- 普通物品：整堆删除，回 `367 item_del`，同步 `Items` 总数。
- 宝石实例：
  1. 读取宝石 `level`，取 `gemDecompose.countByLevel[level]`（越界按 1）；
  2. 删除宝石实例（367）；
  3. 发放 `ZH00118` 对应数量（365/366），发放前检查空位；
  4. 任一步失败整体回滚，不产生“宝石已删、符文未发”。
- 新版装备实例：未穿戴时删除实例并回 367；已穿戴时拒绝（客户端不应发起）。

### 6.5 381 拆分

- 参数：`itemId, count`。
- 校验：存在、可叠加、`1 <= count < 当前数量`、未锁定。
- 行为：
  1. 找空栏；
  2. 原堆数量 `-= count`，回 `366`；
  3. 新堆使用新 `InstID`，数量 `count`，回 `365`；
  4. 两堆 `CType` 相同，分别占独立栏位。
- 空位不足：拒绝，不扣数量。

### 6.6 378 / 382 查询

- 378：参数 `itemId`，回 `368 rpc_client_item_info(itemId, detail)`；`detail` 按 `rpc.cfg` class 61 编码，字段从 `item_meta` 填充。
- 382：参数 `itemType`，回 `373 rpc_client_item_tips(type, id, tips)`；`tips` 使用物品配置的 `tips/desc`。
- 未知物品不回包，记录日志。

### 6.7 384 锁定/解锁

- 参数：`item_lock_t{iLockType, iLockValue}`。
- 当前约定：`iLockType=1, iLockValue=1` 锁定；`1/0` 解锁；其余值拒绝。
- 成功后更新 `ItemLocks[instID]`，回 `368` 刷新详情。
- 客户端当前无入口，本协议先做兼容实现。

### 6.8 858 NPC 出售

- 参数：`itemId, count, npcId, sectionId`。
- 校验：
  - 物品存在、属于本人、未锁定、`cannotdrop=0`；
  - `npcId/sectionId` 必须存在于 `npc_shops.json`（`bag_rules.sell.requireKnownSection=true`）；
  - `info_item_price[itemType]` 存在且 `price_type != 2`；
  - `1 <= count <= 当前数量`。
- 行为：
  1. 扣除数量，回 `366`；扣完回 `367`；
  2. 按 `price * count` 发放货币：`price_type=0` 加铜钱，`1` 加功勋；
  3. 重新下发 495，带上 `propICash`/`propYuanbao` 新值（`entergame.go:233`）；
  4. 保存角色。
- 价格表加载：新增 `item_price` 加载器，解析 `embed/info/info_item_price.lua.dec`，启动校验表非空。

### 6.9 整理排序

客户端本地排序后通过连续 376/379 同步。服务端不需要独立“排序”协议，只需保证：

- 376/379 幂等；
- 任一步失败时保留已成功的移动；
- 不因中间失败清空背包。

## 7. 发放与消耗改造

所有物品发放统一走 `bagGrant`：

- 普通物品：优先并入未满的同类堆（`Amount < iMaxAmount`），否则新建堆；
- 宝石：每个实例独立占位；
- 装备：沿用 `GrantEquipInstance`，但空位判断改为统一 `HasFreeSlots`；
- 空位不足：返回错误，调用方不得继续扣费/扣道具。

所有物品消耗统一走 `bagConsume(cType/instID, amount)`：

- 按堆扣减，跨堆处理；
- 每堆变化回 366，堆清零回 367；
- 扣完 `recomputeItemTotals()`；
- 替换现有直接写 `st.Items` 的路径（发放、任务、商店、副本、旧装备、兽笼等）。

## 8. 登录回放

顺序固定：

1. `374` 下发 `BagSize`；
2. 按 `Slot` 升序回放普通堆叠 `365`；
3. 按 `Slot` 升序回放宝石 `365`；
4. 按 `Slot` 升序回放新版装备 `365`；
5. 旧装备/其他 365 路径保持现有顺序；
6. 重建 `SlotIndex`，不重复下发。

要求：同一账号重复登录，栏位不变；不能出现同一栏位两个物品。

## 9. 错误处理与原子性

- 所有操作先校验后修改；任何校验失败不写入状态。
- 发放/拆解/出售涉及“删除 + 新增”时，先检查目标空位，再删；失败整体回滚。
- 所有对外可见变化必须发对应 365/366/367/369；不发包视为未成功。
- 关键操作后 `SaveAfter` 落盘；落盘失败记录错误但不回滚内存（与现有风格一致）。
- 锁定、cannotdrop、is_important 的提示由客户端负责；服务端只做拒绝。

## 10. 测试计划

单元测试：

- 玩家状态迁移：旧档 `Items` → `BagStacks`，栏位不丢、不重复。
- 376：同页/跨页、目标页满、锁定拒绝。
- 379：移动、交换、from 不匹配拒绝。
- 377：普通丢弃、宝石拆解数量、空位不足回滚、锁定拒绝。
- 381：正常拆分、边界 count、空位不足、锁定拒绝。
- 378/382：存在/不存在物品。
- 384：锁定/解锁、非法值。
- 858：正常出售、部分出售、价格类型 0/1/2、锁定、cannotdrop、数量越界。
- 容量：36/72/108/144 边界；超过 144 的旧档拒绝登录并产出 GM 清单。
- 登录回放：365 数量与存档一致、374 正确、重复登录稳定。

集成测试：

- 无极玄关/杀劫/商店/宝箱发放 → 背包满 → 拒绝且不扣费。
- 拆分后丢弃、出售、再登录，数据一致。
- 整理排序连续 379 后重登，栏位保持。

## 11. 验收标准

- 客户端背包可拖拽换位、跨页移动、整理排序，重登后位置保持。
- 可拆分叠加物品；拆分后两堆可独立丢弃/出售。
- 可丢弃普通物品；宝石丢弃变为结晶符文，数量与客户端提示一致。
- NPC 商店可出售物品，铜钱/功勋增加，物品减少。
- 背包格数由 374 正确显示为 36/72/108/144。
- 背包满时任何发放入口都不会产生半发放或物品丢失。
- 现有物品使用、装备穿戴、宝盒、副本道具链路回归通过。

## 12. 风险与回滚

- 风险 1：`Items` 派生总数与 `BagStacks` 不一致。对策：所有写入口径统一，启动时重算并加一致性测试。
- 风险 2：旧档物品超过 144 格。对策：拒绝登录，产出 GM 清单，不删除、不移动任何物品。
- 风险 3：多堆同 cType 影响旧代码按 cType 发 367。对策：统一改为按实例 id 扣减，逐项回归。
- 回滚：本批新增字段对旧档是增量；如需回滚，保留 `Items/ItemInst` 原字段即可恢复旧逻辑，新增字段不被读取。

## 13. 后续批次

- 第二批：组队核心（345/350/354/357/358/359/361、335/336/340 回包、重登同步）。
- 第三批：380 赠送、自动匹配 949~956/1073~1078、排行队伍 1715/1728/1734/1737、分配设置、跨地图/副本队伍限制。
