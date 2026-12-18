package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

// shajie_item_use.go —— 383 号协议（rpc_server_item_use）与 item_use 节点的处理。
//
// 【383 的 wire】
// rpc.cfg 里 383 的 arg_list 是 [ctx][arg_type:3 槽位][int32][int32]。
// proto.PackCall/UnpackCall 从 ArgList 下标 2 起走，arg_type:3（ctx 槽位）**不上 wire**，
// 所以线上实际是**两个 int32**：(item_id, user_id)。
// 客户端调用点：
//   - game/character/item_mgr.lua.dec:490 / net/item.lua.dec:336 → (ctx, item_id, ctx.get_id(ctx))
//   - game/panel/item/item_panel.lua.dec:346,392 → (ctx, item_info.id, self.target_id)
//   - game/context2.lua.dec:964,1398 → (ctx, op_status_mgr:get_param(), id)
//
// 【第二值不是「作用目标」】
// 第二值是 user_id / target_id：
//   - 背包右键 → net/item.lua.dec:300 的 rpc_server_item_use_ex(ctx, id, 0) → **恒为 0**；
//   - 快捷栏点击 → character/item_mgr.lua.dec:490 传**自己 uid**。
// 且 info_task_item 表**没有 use_type 字段**（只有 info_other_item / info_equip_upgrade_item 有），
// 所以任务物品**走不到客户端的「选目标」分支**（context2.lua.dec:964 那条）。
// 结论：**服务端无法得知玩家想对哪个作用点用** —— 只能按玩家坐标「就近匹配」（A12）。
//
// 【计数按人（A14）】
// item_use 的达成计数存 PlayerState（按人），不走阶段引擎的队伍局共享区。
// 理由：主文档「珍珠按人存 + 阶段引擎按队伍局共享」并用，会让 31036 永不达成。
//
// 【道具不真扣数量（A4）】
// 五个玩法道具都是 RW 类、iMaxAmount=1、cannotdrop。客户端 skill_panel 的 item_change
// 监听会在**数量归零时移除快捷栏图标**，所以使用后不能真扣数量 —— 次数由状态位限制。

const fnServerItemUse = "rpc_server_item_use"

// ItemUseHandler 处理 383：先尝试新版装备穿戴，再按当前任务节点的 item_use 配置判定坐标。
type ItemUseHandler struct {
	FS  *ShajieFlow
	Cfg *proto.RpcConfig
}

func (h ItemUseHandler) Name() string { return fnServerItemUse }

func (h ItemUseHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || a == nil || a.State == nil {
		return
	}
	// args = (item_id, user_id)。第二个值不是作用目标，**必须忽略**，但仍校验其类型。
	const op = "rpc_server_item_use"
	if !guardArgCount(a, op, args, 2, 2) {
		return
	}
	itemID, ok := guardInt32(a, op, args, 0, 1, 2147483647)
	if !ok {
		return
	}
	if _, ok := guardInt32(a, op, args, 1, 0, 2147483647); !ok {
		return
	}
	// 新版装备在普通背包里，右键使用即穿戴；命中后不再走物品规则。
	if h.Cfg != nil && TryWieldEquip(a, h.Cfg, uint32(itemID)) {
		return
	}
	// 旧装备（GE/BE/PE/OE/BT/PT）同理：实例在 LegacyEquipInstances，右键使用即穿戴。
	if h.Cfg != nil && TryWieldLegacyEquip(a, h.Cfg, uint32(itemID)) {
		return
	}
	// 旧宝盒（DH00xxx）右键使用打开「装备宝鉴」（608）；命中后同样不再走物品规则。
	if h.Cfg != nil && TryEquipBoxSelect(a, h.Cfg, itemID) {
		return
	}
	h.FS.OnItemUse(a, itemID)
}

// registerItemUseHandlers 把 383 挂进 dispatch 表。
// 走 cfg.ByName 而不是写死协议号，与既有 handler 一致。
func registerItemUseHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, flow *ShajieFlow) {
	if dispatch == nil || cfg == nil || flow == nil {
		return
	}
	fi := cfg.ByName(fnServerItemUse)
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 %s，383 道具使用不可用", fnServerItemUse)
		return
	}
	dispatch[fi.ID] = ItemUseHandler{FS: flow, Cfg: cfg}
}

// RegisterShajieItemUseHandlers 对外注册入口（main.go 调用）。
func RegisterShajieItemUseHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, flow *ShajieFlow) {
	registerItemUseHandlers(dispatch, cfg, flow)
}
