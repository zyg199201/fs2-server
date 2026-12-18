package handlers

import (
	"fs2server"
	"fs2server/internal/protocol"
)

// shajie_item.go —— 杀劫奖励真正进客户端物品栏（365/366）。
//
// 权威口径（客户端 net/item.lua.dec:3-20 / 75-84）：
//   365 rpc_client_item_add wire 1 值 item_add_t{posinfo:item_pos_t{iBag,iPos},
//       iteminfo:item_info_t{iItemId,cType,iAmount,iLockType,iOwner}}
//       → char.item_mgr:add_item({id,type,count,frame,pos})
//   366 rpc_client_item_amount wire 2 值 (iItemId, amount)
//       → item_mgr:update_item(id, {count=amount})
//
//服务端 PlayerState.Items 只是存档权威；客户端 item_mgr 不读存档，只认这两个包。
//cType（如 ZH00137/LS01021）是配置键，iItemId 必须另给数值实例 id；同一 cType
//再次获得时走 366 增加数量，避免 add_item 拒绝重复 id。

// GrantShajieItem 保留旧函数名，实际统一走 GrantItem（含空位校验与栏位分配）。
func GrantShajieItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, amount uint32) error {
	return GrantItem(a, cfg, cType, amount)
}

// ReplayShajieItems 保留旧函数名兼容 main.go 注入；实际回放已统一到 ReplayBag
// （374 + 普通堆 + 宝石）。新版装备由 ReplayEquipInstances 紧随其后按栏位回放。
func ReplayShajieItems(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	ReplayBag(a, cfg)
}
