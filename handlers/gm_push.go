package handlers

// gm_push.go —— GM 后台推帧原语（main.go 注入 fs2server.Server 的 GmPush*Fn 钩子）。
//
// 背景：fs2server 不能反向 import handlers（会循环），所以 Server 只暴露钩子字段，
// 由 main.go 用 handlers 的封包能力填上。这里提供：
//   - PushBagDelta：背包增量 365/366/367（Add→365、Upd→366、Del→367）。
//   - PushAttr：100/101 属性帧（元宝/金币/经验/等级等实时刷新）。
//   - PushMail：邮箱登录回放（727），清空/发信后刷新邮箱面板。
//
// 这些函数都假设在目标玩家的 actor goroutine 内调用（GmApply 已保证），
// 内部只做封包 + SendOut，不再投递消息（避免自死锁）。

import (
	"fs2server"
	"fs2server/internal/protocol"
)

// PushBagDelta 把一次背包改动推给客户端：新增发 365，数量/格变化发 366，
// 删除发 367。delta 为空时是 no-op。
//
// 关键约束：在线改背包**只能**走增量，不能用 ReplayBag（登录首帧全量回放），
// 否则客户端对重复 iItemId 的 rpc_client_item_add 直接拒绝（shajie_entities.go:435）。
func PushBagDelta(a *fs2server.PlayerActor, cfg *proto.RpcConfig, delta fs2server.GmBagDelta) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	fiAdd := cfg.ByName("rpc_client_item_add")

	// 新增堆 → 365（复用登录回放同款构造，栏位/锁/归属口径一致）。
	for _, s := range delta.Add {
		if fiAdd == nil {
			break
		}
		sendBagItemAdd(a, cfg, st, fiAdd.ID, s.InstID, s.CType, s.Amount, s.Slot)
	}
	// 数量变化 → 366。
	for _, s := range delta.Upd {
		sendItemAmount(a, cfg, s.InstID, s.Amount)
	}
	// 删除 → 367。
	for _, id := range delta.Del {
		sendItemDel(a, cfg, id)
	}
}

// PushAttr 推 495 全量属性帧：元宝/金币/经验/等级改完让客户端数字即时刷新。
// 与 escort.go 的属性刷新同口径（BuildIAttribute(CharAttributes(st)) 产出定长
// pid=495 帧，不走 rpc.cfg 的 PackCall）。
func PushAttr(a *fs2server.PlayerActor, _ *proto.RpcConfig) {
	if a == nil || a.State == nil {
		return
	}
	a.SendOut(fs2server.BuildIAttribute(fs2server.CharAttributes(a.State)))
}

// PushMail 推邮箱回放（727）：发信/清空后让邮箱面板刷新。
// 复用登录回放 ReplayMail（客户端邮箱面板不读存档）。
func PushMail(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	ReplayMail(a, cfg)
}
